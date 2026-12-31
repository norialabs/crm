import { Link, router, usePage } from '@inertiajs/react';
import {
    BadgePercent,
    Bell,
    Boxes,
    Building2,
    Send,
    CalendarClock,
    ChartColumn,
    ArrowLeftRight,
    Check,
    CheckCheck,
    CheckCircle2,
    ChevronsUpDown,
    Handshake,
    Inbox,
    KanbanSquare,
    Keyboard,
    LayoutDashboard,
    Lightbulb,
    ListChecks,
    LogOut,
    Menu,
    NotebookPen,
    Monitor,
    Moon,
    Package,
    PanelLeftClose,
    PanelLeftOpen,
    Plus,
    Search,
    Settings,
    ShieldCheck,
    Sparkles,
    Sun,
    Target,
    Trophy,
    UserRound,
    Users,
    Zap,
} from 'lucide-react';
import { type ReactNode, Suspense, lazy, useCallback, useEffect, useRef, useState } from 'react';
import { BrandMark, Logo, PoweredBy, WorkspaceMark, brandStyle, type WorkspaceBrand } from '@/components/brand';
import { Avatar, CloseButton, Dialog, MenuHeader, Readout, ReadoutGrid, cx, modifierKey } from '@/components/ui';
import { ago } from '@/lib/format';
import type { SharedProps } from '@/types';

const EditActivity = lazy(() => import('@/components/activity').then((m) => ({ default: m.EditActivity })));
const ScheduleNext = lazy(() => import('@/components/activity').then((m) => ({ default: m.ScheduleNext })));
const PhoneSend = lazy(() => import('@/components/messages').then((m) => ({ default: m.PhoneSend })));
const AskDrawer = lazy(() => import('@/components/assistant').then((m) => ({ default: m.AskDrawer })));
const CommandPalette = lazy(() => import('@/components/records').then((m) => ({ default: m.CommandPalette })));

function Replay({ eventName, detail }: { eventName: string; detail: unknown }) {
    useEffect(() => {
        window.dispatchEvent(detail === undefined ? new Event(eventName) : new CustomEvent(eventName, { detail }));
    }, [eventName, detail]);
    return null;
}

function LazyOverlay({ eventName, cmdK, children }: { eventName: string; cmdK?: boolean; children: ReactNode }) {
    const [pending, setPending] = useState<{ detail: unknown } | null>(null);

    useEffect(() => {
        if (pending) return;
        const wake = (event: Event) => {
            setPending({ detail: (event as CustomEvent).detail });
        };
        const onKey = (event: globalThis.KeyboardEvent) => {
            if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
                event.preventDefault();
                setPending({ detail: undefined });
            }
        };
        window.addEventListener(eventName, wake);
        if (cmdK) window.addEventListener('keydown', onKey);
        return () => {
            window.removeEventListener(eventName, wake);
            if (cmdK) window.removeEventListener('keydown', onKey);
        };
    }, [eventName, cmdK, pending]);

    if (!pending) return null;

    return (
        <Suspense fallback={null}>
            {children}
            <Replay eventName={eventName} detail={pending.detail} />
        </Suspense>
    );
}

function SidebarSearchButton({ compact }: { compact?: boolean }) {
    return (
        <button
            type="button"
            title={compact ? `Search (${modifierKey} K)` : undefined}
            aria-label={compact ? 'Search' : undefined}
            onClick={() => window.dispatchEvent(new Event('open-search'))}
            className={cx(
                'flex h-9 w-full items-center rounded-md border bg-background text-sm text-muted-foreground transition-colors hover:border-ring/40 hover:text-foreground',
                compact ? 'justify-center px-0' : 'gap-2 px-2.5',
            )}
        >
            <Search className="size-4 shrink-0" />
            {!compact && (
                <>
                    <span className="flex-1 text-left">Search</span>
                    <kbd className="figure rounded border px-1 text-[10px]">{modifierKey} K</kbd>
                </>
            )}
        </button>
    );
}

function SidebarAskButton({ compact }: { compact?: boolean }) {
    return (
        <button
            type="button"
            title={compact ? 'Ask the assistant' : undefined}
            aria-label={compact ? 'Ask the assistant' : undefined}
            onClick={() => window.dispatchEvent(new Event('open-ask'))}
            className={cx(
                'flex h-9 w-full items-center rounded-md border bg-background text-sm text-muted-foreground transition-colors hover:border-ring/40 hover:text-foreground',
                compact ? 'justify-center px-0' : 'gap-2 px-2.5',
            )}
        >
            <Sparkles className="size-4 shrink-0 text-primary" />
            {!compact && <span className="flex-1 text-left">Ask</span>}
        </button>
    );
}

type NavItem = { label: string; path: string; icon: typeof LayoutDashboard; feature?: string };
type NavSection = { group: string | null; partners?: boolean; items: NavItem[] };

const navigation: NavSection[] = [
    {
        group: null,
        items: [
            { label: 'Dashboard', path: '', icon: LayoutDashboard },
            { label: 'Inbox', path: '/inbox', icon: Inbox },
            { label: 'Notifications', path: '/notifications', icon: Bell },
            { label: 'Suggestions', path: '/suggestions', icon: Lightbulb, feature: 'agents' },
            { label: 'Tasks', path: '/tasks', icon: ListChecks, feature: 'tasks' },
        ],
    },
    {
        group: 'Sales',
        items: [
            { label: 'Deals', path: '/deals', icon: KanbanSquare, feature: 'deals' },
            { label: 'Forecast', path: '/forecast', icon: Target, feature: 'forecast' },
            { label: 'Reports', path: '/reports', icon: ChartColumn, feature: 'reports' },
            { label: 'Products', path: '/products', icon: Package, feature: 'products' },
        ],
    },
    {
        group: 'Customers',
        items: [
            { label: 'Companies', path: '/companies', icon: Building2, feature: 'companies' },
            { label: 'Outreach', path: '/outreach', icon: Send, feature: 'outreach' },
            { label: 'Contacts', path: '/contacts', icon: Users },
        ],
    },
    {
        group: 'Partners',
        partners: true,
        items: [
            { label: 'Partners', path: '/partners', icon: Handshake, feature: 'partners' },
            { label: 'Commissions', path: '/commissions', icon: BadgePercent, feature: 'partners' },
        ],
    },
    {
        group: 'Admin',
        items: [
            { label: 'Automations', path: '/automations', icon: Zap, feature: 'automations' },
            { label: 'Settings', path: '/settings/workspace', icon: Settings },
        ],
    },
];

function useNavigation() {
    const { object_types, tenant } = useShared();
    const kinds = object_types ?? [];
    const features = tenant?.features;
    const base =
        kinds.length === 0 || (features && !features.records)
            ? navigation
            : (() => {
                  const records: NavSection = {
                      group: 'Records',
                      partners: false,
                      items: kinds.map((kind) => ({
                          label: kind.plural,
                          path: `/records?type=${kind.key}`,
                          icon: Boxes,
                      })),
                  };
                  const at = navigation.findIndex((section) => section.group === 'Customers') + 1;
                  return [...navigation.slice(0, at), records, ...navigation.slice(at)];
              })();
    if (!features) return base;
    return base
        .map((section) => ({
            ...section,
            items: section.items.filter((item) => !item.feature || features[item.feature]),
        }))
        .filter((section) => section.items.length > 0);
}

export function useShared(): SharedProps {
    return usePage().props as unknown as SharedProps;
}

export function useOpenOnNew(open: () => void) {
    useEffect(() => {
        const url = new URL(window.location.href);
        if (!url.searchParams.has('new')) return;
        url.searchParams.delete('new');
        window.history.replaceState(window.history.state, '', url.pathname + url.search + url.hash);
        open();
    }, []);
}

const quickAdds: Array<{
    key: string;
    label: string;
    href: string;
    icon: typeof LayoutDashboard;
    feature?: string;
}> = [
    { key: 'd', label: 'Deal', href: '/deals?new=1', icon: KanbanSquare, feature: 'deals' },
    { key: 'p', label: 'Contact', href: '/contacts?new=1', icon: Users },
    { key: 'o', label: 'Company', href: '/companies?new=1', icon: Building2, feature: 'companies' },
    { key: 't', label: 'Task', href: '/tasks?new=1', icon: ListChecks, feature: 'tasks' },
];

function typing(target: EventTarget | null): boolean {
    const element = target as HTMLElement | null;
    return !!element && (element.isContentEditable || ['INPUT', 'TEXTAREA', 'SELECT'].includes(element.tagName));
}

function QuickAdd({ compact }: { compact?: boolean }) {
    const { tenant } = useShared();
    const allowedQuickAdds = quickAdds.filter(
        (entry) => !entry.feature || !tenant?.features || tenant.features[entry.feature],
    );
    const [open, setOpen] = useState(false);
    const root = useRef<HTMLDivElement>(null);

    useEffect(() => {
        const onKey = (event: globalThis.KeyboardEvent) => {
            if (event.metaKey || event.ctrlKey || event.altKey || typing(event.target)) return;
            if (event.key === 'Escape') setOpen(false);
            if (event.key === 'n') {
                event.preventDefault();
                setOpen((current) => !current);
                return;
            }
            if (!open) return;
            const choice = allowedQuickAdds.find((entry) => entry.key === event.key);
            if (choice) {
                event.preventDefault();
                setOpen(false);
                router.visit(choice.href);
            }
        };
        const onClick = (event: MouseEvent) => !root.current?.contains(event.target as Node) && setOpen(false);
        document.addEventListener('keydown', onKey);
        document.addEventListener('mousedown', onClick);
        return () => {
            document.removeEventListener('keydown', onKey);
            document.removeEventListener('mousedown', onClick);
        };
    }, [open, allowedQuickAdds]);

    return (
        <div ref={root} className="relative">
            <button
                type="button"
                title={compact ? 'New (N)' : undefined}
                aria-label={compact ? 'New' : undefined}
                onClick={() => setOpen(!open)}
                className={cx(
                    'flex h-9 w-full items-center rounded-md bg-primary text-sm font-medium text-primary-foreground transition-colors hover:bg-primary/90',
                    compact ? 'justify-center px-0' : 'gap-2 px-2.5',
                )}
            >
                <Plus className="size-4 shrink-0" />
                {!compact && (
                    <>
                        <span className="flex-1 text-left">New</span>
                        <kbd className="figure rounded-sm bg-white/15 px-1.5 text-[10px] leading-4">N</kbd>
                    </>
                )}
            </button>
            {open && (
                <div
                    className={cx(
                        'absolute top-full z-40 mt-1 animate-settle rounded-md border bg-card pb-1 shadow-lg shadow-black/5',
                        compact ? 'left-0 w-52' : 'inset-x-0',
                    )}
                >
                    <MenuHeader title="Add" onClose={() => setOpen(false)} />
                    {allowedQuickAdds.map(({ key, label, href, icon: Icon }) => (
                        <Link
                            key={key}
                            href={href}
                            onClick={() => setOpen(false)}
                            className="flex items-center gap-2.5 px-3 py-2 text-sm hover:bg-accent"
                        >
                            <Icon className="size-4 text-muted-foreground" strokeWidth={1.75} />
                            <span className="flex-1">{label}</span>
                            <kbd className="figure rounded-sm border px-1.5 text-[10px] leading-4 text-muted-foreground uppercase">
                                {key}
                            </kbd>
                        </Link>
                    ))}
                </div>
            )}
        </div>
    );
}

export function useTenant() {
    const tenant = useShared().tenant;

    if (!tenant) throw new Error('This page needs a workspace.');

    return tenant;
}

const sidebarKey = 'noria:sidebar-collapsed';

export function AppLayout({ children }: { children: ReactNode }) {
    const { tenant, seats, unread, suggestions } = useShared();
    const counts: Record<string, number> = { '/notifications': unread ?? 0, '/suggestions': suggestions ?? 0 };
    const { url } = usePage();
    const [collapsed, setCollapsed] = useState(() => {
        if (typeof window === 'undefined') return false;
        return window.localStorage.getItem(sidebarKey) === '1';
    });
    const toggleSidebar = () => {
        const next = !collapsed;
        setCollapsed(next);
        window.localStorage.setItem(sidebarKey, next ? '1' : '0');
    };
    if (!tenant) return <>{children}</>;

    const current = url.split('?')[0] ?? '';

    const sections = useNavigation();
    const isActive = (path: string) => {
        if (path.includes('?')) return url === path || url.startsWith(`${path}&`);
        if (path === '') return current === '/' || current === '';
        if (path === '/settings/workspace') return current.startsWith('/settings');
        return current === path || current.startsWith(`${path}/`);
    };

    const sidebar = (
        <aside
            className={cx(
                'flex h-full flex-col border-r bg-card transition-[width] duration-200',
                collapsed ? 'w-16' : 'w-60',
            )}
        >
            <div
                className={cx(
                    'flex h-12 shrink-0 items-center',
                    collapsed ? 'justify-center px-2' : 'justify-between px-4',
                )}
            >
                {collapsed ? (
                    <Link href="/" title={tenant.name} className="flex items-center justify-center">
                        <BrandMark className="size-7" />
                    </Link>
                ) : (
                    <Logo className="h-7" />
                )}
            </div>
            <WorkspaceSwitcher current={tenant.name} slug={tenant.slug} seats={seats} compact={collapsed} />
            <div className="space-y-1.5 px-2 pt-3">
                <QuickAdd compact={collapsed} />
                <SidebarSearchButton compact={collapsed} />
                <SidebarAskButton compact={collapsed} />
            </div>
            <nav className="flex-1 space-y-4 overflow-y-auto px-2 py-3 [scrollbar-width:thin]">
                {sections
                    .filter((section) => !section.partners || tenant.partners)
                    .map((section) => (
                        <div key={section.group ?? 'main'} className="space-y-0.5">
                            {section.group && !collapsed && <p className="eyebrow px-2.5 pb-1">{section.group}</p>}
                            {section.items.map(({ label, path, icon: Icon }) => {
                                const badge = counts[path] ?? 0;
                                return (
                                    <Link
                                        key={label}
                                        href={path || '/'}
                                        prefetch
                                        title={collapsed ? label : undefined}
                                        aria-label={collapsed ? label : undefined}
                                        className={cx(
                                            'relative flex h-8 items-center rounded-md text-sm transition-colors',
                                            collapsed ? 'justify-center px-0' : 'gap-2.5 px-2.5',
                                            isActive(path)
                                                ? 'bg-secondary font-medium text-foreground'
                                                : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                                        )}
                                    >
                                        <Icon className="size-4 shrink-0" strokeWidth={1.75} />
                                        {!collapsed && <span className="truncate">{label}</span>}
                                        {badge > 0 &&
                                            (collapsed ? (
                                                <span className="absolute top-1.5 right-2 size-2 rounded-full bg-primary ring-2 ring-card" />
                                            ) : (
                                                <span className="figure ml-auto rounded-sm bg-primary px-1.5 text-[11px] leading-5 font-medium text-primary-foreground">
                                                    {badge}
                                                </span>
                                            ))}
                                    </Link>
                                );
                            })}
                        </div>
                    ))}
            </nav>
            <div className="border-t p-2">
                <AccountMenu placement="up" compact={collapsed} />
            </div>
        </aside>
    );

    return (
        <div
            className={cx(
                'flex min-h-dvh [--bottom-inset:calc(3.5rem+env(safe-area-inset-bottom))] lg:[--bottom-inset:0px]',
                collapsed ? 'lg:[--sidebar-w:4rem]' : 'lg:[--sidebar-w:15rem]',
            )}
        >
            <div className="sticky top-0 hidden h-dvh lg:block">{sidebar}</div>
            <div className="flex min-w-0 flex-1 flex-col">
                <header className="sticky top-0 z-30 flex h-14 shrink-0 items-center gap-2 border-b bg-card/90 px-4 backdrop-blur sm:px-6 lg:h-12">
                    <button
                        type="button"
                        onClick={toggleSidebar}
                        title={collapsed ? 'Expand sidebar' : 'Collapse sidebar'}
                        aria-label={collapsed ? 'Expand sidebar' : 'Collapse sidebar'}
                        className="hidden rounded-md p-1.5 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground lg:inline-flex"
                    >
                        {collapsed ? <PanelLeftOpen className="size-4" /> : <PanelLeftClose className="size-4" />}
                    </button>
                    {collapsed ? (
                        <button
                            type="button"
                            onClick={() => window.dispatchEvent(new Event('open-search'))}
                            className="hidden h-8 w-64 items-center gap-2 rounded-md border bg-background px-2.5 text-xs text-muted-foreground transition-colors hover:border-ring/40 hover:text-foreground lg:inline-flex"
                        >
                            <Search className="size-3.5 shrink-0" />
                            <span className="flex-1 text-left">Search records or commands</span>
                            <kbd className="figure rounded border px-1 text-[10px]">{modifierKey} K</kbd>
                        </button>
                    ) : (
                        <span className="hidden text-xs font-medium text-muted-foreground lg:inline">
                            {tenant.name}
                        </span>
                    )}
                    <BrandMark className="size-6 lg:hidden" />
                    <button
                        type="button"
                        onClick={() => window.dispatchEvent(new Event('noria:workspaces'))}
                        className="flex min-w-0 items-center gap-1 rounded-md py-1 text-left text-sm font-semibold lg:hidden"
                    >
                        <span className="truncate">{tenant.name}</span>
                        <ChevronsUpDown className="size-3.5 shrink-0 text-muted-foreground" />
                    </button>
                    <div className="ml-auto flex items-center gap-1">
                        <button
                            type="button"
                            title="Search"
                            aria-label="Search"
                            onClick={() => window.dispatchEvent(new Event('open-search'))}
                            className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground lg:hidden"
                        >
                            <Search className="size-[18px]" />
                        </button>
                        <button
                            type="button"
                            title="Ask the assistant"
                            aria-label="Ask the assistant"
                            onClick={() => window.dispatchEvent(new Event('open-ask'))}
                            className="rounded-md p-2 text-muted-foreground hover:bg-accent hover:text-foreground"
                        >
                            <Sparkles className="size-[18px]" />
                        </button>
                        <button
                            type="button"
                            title="Keyboard shortcuts (?)"
                            aria-label="Keyboard shortcuts"
                            onClick={() => window.dispatchEvent(new Event('noria:shortcuts'))}
                            className="hidden rounded-md p-2 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground lg:inline-flex"
                        >
                            <Keyboard className="size-[17px]" />
                        </button>
                        <NotificationsBell unread={unread ?? 0} />
                        <div className="ml-1">
                            <AccountMenu placement="down" compact />
                        </div>
                    </div>
                </header>
                <SubscriptionBanner tenant={tenant} />
                <main className="flex-1 pb-[var(--bottom-inset)]">{children}</main>
                <MobileNav current={current} partners={tenant.partners} unread={unread ?? 0} counts={counts} />
            </div>
            <Toasts />
            <ShortcutsDialog />
            <LazyOverlay eventName="open-search" cmdK>
                <CommandPalette />
            </LazyOverlay>
            <LazyOverlay eventName="open-ask">
                <AskDrawer />
            </LazyOverlay>
            <LazyOverlay eventName="noria:schedule-next">
                <ScheduleNext />
            </LazyOverlay>
            <LazyOverlay eventName="noria:edit-activity">
                <EditActivity />
            </LazyOverlay>
            <LazyOverlay eventName="noria:phone-send">
                <PhoneSend />
            </LazyOverlay>
        </div>
    );
}

function WorkspaceSwitcher({
    current,
    slug,
    seats,
    compact,
}: {
    current: string;
    slug: string;
    seats: SharedProps['seats'];
    compact?: boolean;
}) {
    const [open, setOpen] = useState(false);
    const root = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (!open) return;
        const close = (event: MouseEvent) => !root.current?.contains(event.target as Node) && setOpen(false);
        document.addEventListener('mousedown', close);
        return () => document.removeEventListener('mousedown', close);
    }, [open]);

    return (
        <div ref={root} className="relative border-y p-2">
            <button
                type="button"
                title={compact ? current : undefined}
                onClick={() => setOpen(!open)}
                className={cx(
                    'flex h-10 w-full items-center rounded-md text-left hover:bg-accent',
                    compact ? 'justify-center px-0' : 'gap-2.5 px-2',
                )}
            >
                <span className="flex size-7 shrink-0 items-center justify-center rounded-md bg-primary font-display text-sm font-bold text-primary-foreground">
                    {current[0]?.toUpperCase()}
                </span>
                {!compact && (
                    <>
                        <span className="min-w-0 flex-1 truncate text-sm font-semibold">{current}</span>
                        <ChevronsUpDown className="size-4 text-muted-foreground" />
                    </>
                )}
            </button>
            {open && (
                <div
                    className={cx(
                        'absolute top-full z-40 mt-1 animate-settle rounded-md border bg-card pb-1 shadow-lg shadow-black/5',
                        compact ? 'left-2 w-60' : 'inset-x-2',
                    )}
                >
                    <MenuHeader title="Switch workspace" onClose={() => setOpen(false)} />
                    {seats.map((seat) => (
                        <Link
                            key={seat.slug}
                            href={`/workspaces/${seat.id}/switch`}
                            method="post"
                            as="button"
                            className={cx(
                                'flex w-full items-center justify-between px-3 py-2 text-sm hover:bg-accent',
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

const quickJumps: Array<{
    label: string;
    href: string;
    icon: typeof LayoutDashboard;
    feature?: string;
}> = [
    { label: 'Inbox', href: '/inbox', icon: Inbox },
    { label: 'Contacts', href: '/contacts', icon: Users },
    { label: 'Companies', href: '/companies', icon: Building2, feature: 'companies' },
    { label: 'Suggestions', href: '/suggestions', icon: Lightbulb, feature: 'agents' },
];

const quickCreates: Array<{
    label: string;
    href: string;
    icon: typeof LayoutDashboard;
    feature?: string;
}> = [
    { label: 'Deal', href: '/deals?new=1', icon: KanbanSquare, feature: 'deals' },
    { label: 'Contact', href: '/contacts?new=1', icon: Users },
    { label: 'Company', href: '/companies?new=1', icon: Building2, feature: 'companies' },
    { label: 'Task', href: '/tasks?new=1', icon: ListChecks, feature: 'tasks' },
];

function BottomSheet({
    open,
    onClose,
    title,
    children,
}: {
    open: boolean;
    onClose: () => void;
    title: string;
    children: ReactNode;
}) {
    const panel = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (!open) return;
        const previous = document.activeElement as HTMLElement | null;
        panel.current?.focus();
        const onKey = (event: globalThis.KeyboardEvent) => event.key === 'Escape' && onClose();
        document.addEventListener('keydown', onKey);
        document.body.style.overflow = 'hidden';
        return () => {
            document.removeEventListener('keydown', onKey);
            document.body.style.overflow = '';
            previous?.focus();
        };
    }, [open, onClose]);

    if (!open) return null;

    return (
        <div className="fixed inset-0 z-[60] lg:hidden" role="dialog" aria-modal="true" aria-label={title}>
            <button
                type="button"
                aria-label="Close"
                className="absolute inset-0 animate-fade-in bg-black/40"
                onClick={onClose}
            />
            <div
                ref={panel}
                tabIndex={-1}
                className="absolute inset-x-0 bottom-0 max-h-[85dvh] animate-sheet-up overflow-y-auto rounded-t-2xl border-t bg-card pb-[calc(env(safe-area-inset-bottom)+1rem)] shadow-2xl outline-none"
            >
                <div className="sticky top-0 bg-card pt-2.5 pb-1">
                    <span className="mx-auto block h-1 w-10 rounded-full bg-border" />
                    <div className="flex items-center justify-between gap-2 pt-2 pr-3 pl-5">
                        <p className="text-sm font-semibold">{title}</p>
                        <CloseButton onClose={onClose} className="size-9" />
                    </div>
                </div>
                {children}
            </div>
        </div>
    );
}

function SheetTile({
    href,
    label,
    icon: Icon,
    badge,
}: {
    href: string;
    label: string;
    icon: typeof Bell;
    badge?: number;
}) {
    return (
        <Link
            href={href}
            className="relative flex flex-col items-center gap-1.5 rounded-xl px-1 py-3 text-center text-xs font-medium text-foreground/90 active:bg-accent"
        >
            <span className="flex size-11 items-center justify-center rounded-xl bg-secondary text-foreground">
                <Icon className="size-5" strokeWidth={1.9} />
            </span>
            <span className="max-w-full truncate">{label}</span>
            {!!badge && (
                <span className="figure absolute top-2 right-[calc(50%-1.6rem)] min-w-4 rounded-full bg-primary px-1 text-[10px] leading-4 font-semibold text-primary-foreground ring-2 ring-card">
                    {badge > 99 ? '99+' : badge}
                </span>
            )}
        </Link>
    );
}

function WorkspaceList({ seats, slug, onPick }: { seats: SharedProps['seats']; slug: string; onPick?: () => void }) {
    return (
        <ul className="space-y-1">
            {seats.map((seat) => {
                const current = seat.slug === slug;
                return (
                    <li key={seat.slug}>
                        <Link
                            href={current ? '#' : `/workspaces/${seat.id}/switch`}
                            method={current ? undefined : 'post'}
                            as="button"
                            disabled={current}
                            onClick={onPick}
                            className={cx(
                                'flex w-full items-center gap-3 rounded-lg px-2 py-2 text-left',
                                current ? 'bg-secondary' : 'active:bg-accent',
                            )}
                        >
                            <span className="flex size-8 shrink-0 items-center justify-center rounded-md bg-primary font-display text-sm font-bold text-primary-foreground">
                                {seat.name[0]?.toUpperCase()}
                            </span>
                            <span className="min-w-0 flex-1">
                                <span className="block truncate text-sm font-medium">{seat.name}</span>
                                <span className="block text-xs text-muted-foreground capitalize">{seat.role}</span>
                            </span>
                            {current && <Check className="size-4 text-primary" />}
                        </Link>
                    </li>
                );
            })}
            <li>
                <Link
                    href="/workspaces?all=1"
                    className="flex w-full items-center gap-3 rounded-lg px-2 py-2 text-sm text-muted-foreground active:bg-accent"
                >
                    <span className="flex size-8 items-center justify-center rounded-md border border-dashed">
                        <Plus className="size-4" />
                    </span>
                    New workspace
                </Link>
            </li>
        </ul>
    );
}

function MobileNav({
    current,
    partners,
    unread,
    counts,
}: {
    current: string;
    partners: boolean;
    unread: number;
    counts: Record<string, number>;
}) {
    const { auth, tenant, seats } = useShared();
    const sections = useNavigation();
    const [open, setOpen] = useState<'menu' | 'add' | 'workspaces' | null>(null);
    const close = useCallback(() => setOpen(null), []);

    useEffect(() => router.on('navigate', () => setOpen(null)), []);

    useEffect(() => {
        const show = () => setOpen('workspaces');
        window.addEventListener('noria:workspaces', show);
        return () => window.removeEventListener('noria:workspaces', show);
    }, []);

    useEffect(() => {
        if (open !== 'menu') return;
        const onKey = (event: globalThis.KeyboardEvent) => event.key === 'Escape' && close();
        document.addEventListener('keydown', onKey);
        document.body.style.overflow = 'hidden';
        return () => {
            document.removeEventListener('keydown', onKey);
            document.body.style.overflow = '';
        };
    }, [open, close]);

    if (!tenant) return null;

    const on = (path: string) =>
        path === '' ? current === '/' || current === '' : current === path || current.startsWith(`${path}/`);
    const tabs = [
        { label: 'Dashboard', href: '/', icon: LayoutDashboard, active: on('') },
        { label: 'Deals', href: '/deals', icon: KanbanSquare, active: on('/deals') },
        null,
        { label: 'Tasks', href: '/tasks', icon: ListChecks, active: on('/tasks') },
    ];
    const menuActive = !tabs.some((tab) => tab?.active) || open === 'menu';
    const tab =
        'flex min-h-14 min-w-0 flex-col items-center justify-center gap-0.5 px-0.5 text-[11px] leading-[14px] font-medium transition-colors active:opacity-70';
    const pill = 'flex h-7 w-14 items-center justify-center rounded-full transition-colors duration-200';

    return (
        <>
            <nav
                aria-label="Main"
                className="fixed inset-x-0 bottom-0 z-40 border-t bg-card/90 pb-[env(safe-area-inset-bottom)] backdrop-blur-xl lg:hidden"
            >
                <div className="mx-auto grid h-14 max-w-md grid-cols-5">
                    {tabs.map((entry, index) =>
                        entry ? (
                            <Link
                                key={entry.href}
                                href={entry.href}
                                aria-current={entry.active ? 'page' : undefined}
                                className={cx(tab, entry.active ? 'text-primary' : 'text-muted-foreground')}
                            >
                                <span className={cx(pill, entry.active && 'bg-primary/12')}>
                                    <entry.icon className="size-[22px]" strokeWidth={entry.active ? 2.3 : 1.9} />
                                </span>
                                <span className="max-w-full truncate">{entry.label}</span>
                            </Link>
                        ) : (
                            <button
                                key={`add-${index}`}
                                type="button"
                                aria-label="Add"
                                onClick={() => setOpen('add')}
                                className="flex items-center justify-center active:opacity-80"
                            >
                                <span className="flex size-11 items-center justify-center rounded-full bg-primary text-primary-foreground shadow-lg shadow-primary/30">
                                    <Plus className="size-6" strokeWidth={2.3} />
                                </span>
                            </button>
                        ),
                    )}
                    <button
                        type="button"
                        onClick={() => setOpen('menu')}
                        aria-expanded={open === 'menu'}
                        className={cx(tab, menuActive ? 'text-primary' : 'text-muted-foreground')}
                    >
                        <span className={cx(pill, 'relative', menuActive && 'bg-primary/12')}>
                            <Menu className="size-[22px]" strokeWidth={menuActive ? 2.3 : 1.9} />
                            {unread > 0 || (counts['/suggestions'] ?? 0) > 0 ? (
                                <span className="absolute top-0.5 right-3 size-2 rounded-full bg-primary ring-2 ring-card" />
                            ) : null}
                        </span>
                        <span>Menu</span>
                    </button>
                </div>
            </nav>
            {open === 'menu' && (
                <div className="fixed inset-0 z-[60] lg:hidden" role="dialog" aria-modal="true" aria-label="Menu">
                    <button
                        type="button"
                        aria-label="Close menu"
                        className="absolute inset-0 animate-fade-in bg-black/40"
                        onClick={close}
                    />
                    <aside className="absolute inset-y-0 left-0 flex w-[min(22rem,88vw)] animate-slide-in flex-col bg-card shadow-2xl">
                        <div className="flex h-14 shrink-0 items-center justify-between gap-2 border-b pr-2 pl-4 pt-[env(safe-area-inset-top)]">
                            <Logo className="h-7" />
                            <CloseButton onClose={close} label="Close menu" className="size-10" />
                        </div>
                        <div className="flex-1 overflow-y-auto px-3 py-3">
                            <p className="eyebrow px-2 pb-1.5">Workspace</p>
                            <WorkspaceList seats={seats} slug={tenant.slug} />
                            {sections
                                .filter((group) => !group.partners || partners)
                                .map((group) => (
                                    <div key={group.group ?? 'main'} className="mt-4">
                                        {group.group && <p className="eyebrow px-2 pb-1.5">{group.group}</p>}
                                        {group.items.map(({ label, path, icon: Icon }) => (
                                            <Link
                                                key={path}
                                                href={path || '/'}
                                                aria-current={on(path) ? 'page' : undefined}
                                                className={cx(
                                                    'flex h-11 items-center gap-3 rounded-lg px-2 text-[15px]',
                                                    on(path)
                                                        ? 'bg-secondary font-medium text-foreground'
                                                        : 'text-foreground/85 active:bg-accent',
                                                )}
                                            >
                                                <Icon className="size-5 text-muted-foreground" strokeWidth={1.75} />
                                                <span className="flex-1">{label}</span>
                                                {(counts[path] ?? 0) > 0 && (
                                                    <span className="figure rounded-full bg-primary px-1.5 text-[11px] leading-5 font-semibold text-primary-foreground">
                                                        {counts[path]}
                                                    </span>
                                                )}
                                            </Link>
                                        ))}
                                    </div>
                                ))}
                        </div>
                        {auth.user && (
                            <div className="flex shrink-0 items-center gap-3 border-t px-4 py-3 pb-[calc(env(safe-area-inset-bottom)+0.75rem)]">
                                <Link href="/account" className="flex min-w-0 flex-1 items-center gap-3">
                                    <Avatar user={auth.user} size="lg" />
                                    <span className="min-w-0">
                                        <span className="block truncate text-sm font-semibold">{auth.user.name}</span>
                                        <span className="figure block truncate text-xs text-muted-foreground">
                                            {auth.user.email}
                                        </span>
                                    </span>
                                </Link>
                                <Link
                                    href="/logout"
                                    method="post"
                                    as="button"
                                    title="Sign out"
                                    className="rounded-md p-2.5 text-muted-foreground active:bg-accent"
                                >
                                    <LogOut className="size-5" />
                                    <span className="sr-only">Sign out</span>
                                </Link>
                            </div>
                        )}
                    </aside>
                </div>
            )}
            <BottomSheet open={open === 'add'} onClose={close} title="Quick actions">
                <div className="space-y-3 px-3 pt-2">
                    <div>
                        <p className="eyebrow px-2 pb-1">Create</p>
                        <div className="grid grid-cols-4 gap-1">
                            {quickCreates
                                .filter((entry) => !entry.feature || !tenant.features || tenant.features[entry.feature])
                                .map((entry) => (
                                    <SheetTile key={entry.label} {...entry} />
                                ))}
                        </div>
                    </div>
                    <div className="border-t pt-3">
                        <p className="eyebrow px-2 pb-1">Jump to</p>
                        <div className="grid grid-cols-4 gap-1">
                            {quickJumps
                                .filter((entry) => !entry.feature || !tenant.features || tenant.features[entry.feature])
                                .map((entry) => (
                                    <SheetTile key={entry.label} {...entry} badge={counts[entry.href]} />
                                ))}
                        </div>
                    </div>
                </div>
            </BottomSheet>
            <BottomSheet open={open === 'workspaces'} onClose={close} title="Switch workspace">
                <div className="px-3 pt-1">
                    <WorkspaceList seats={seats} slug={tenant.slug} onPick={close} />
                </div>
            </BottomSheet>
        </>
    );
}

interface LatestNotification {
    id: string;
    title: string;
    body: string | null;
    read_at: string | null;
    created_at: string;
    workspace: string;
}

function NotificationsBell({ unread }: { unread: number }) {
    const [open, setOpen] = useState(false);
    const [items, setItems] = useState<LatestNotification[] | null>(null);
    const [workspaces, setWorkspaces] = useState(1);
    const root = useRef<HTMLDivElement>(null);

    useEffect(() => router.on('navigate', () => setOpen(false)), []);

    useEffect(() => {
        if (!open) return;
        const controller = new AbortController();
        fetch('/notifications/latest', { headers: { Accept: 'application/json' }, signal: controller.signal })
            .then((response) => (response.ok ? response.json() : { notifications: [], workspaces: 1 }))
            .then((body: { notifications: LatestNotification[]; workspaces: number }) => {
                setItems(body.notifications);
                setWorkspaces(body.workspaces);
            })
            .catch(() => undefined);
        const close = (event: MouseEvent | globalThis.KeyboardEvent) => {
            if (
                event instanceof globalThis.KeyboardEvent
                    ? event.key === 'Escape'
                    : !root.current?.contains(event.target as Node)
            )
                setOpen(false);
        };
        document.addEventListener('mousedown', close);
        document.addEventListener('keydown', close);
        return () => {
            controller.abort();
            document.removeEventListener('mousedown', close);
            document.removeEventListener('keydown', close);
        };
    }, [open, unread]);

    return (
        <div ref={root} className="relative">
            <button
                type="button"
                title="Notifications"
                aria-label={unread > 0 ? `Notifications, ${unread} unread` : 'Notifications'}
                aria-expanded={open}
                onClick={() => setOpen(!open)}
                className={cx(
                    'relative rounded-md p-2 text-muted-foreground transition-colors hover:bg-accent hover:text-foreground',
                    open && 'bg-accent text-foreground',
                )}
            >
                <Bell className="size-[18px]" />
                {unread > 0 && (
                    <span className="figure absolute top-1 right-1 min-w-4 rounded-full bg-primary px-1 text-center text-[10px] leading-4 font-semibold text-primary-foreground ring-2 ring-card">
                        {unread > 99 ? '99+' : unread}
                    </span>
                )}
            </button>
            {open && (
                <div className="absolute top-full right-0 z-50 mt-2 w-[min(24rem,calc(100vw-2rem))] animate-settle overflow-hidden rounded-lg border bg-card shadow-xl shadow-black/10">
                    <div className="flex items-center justify-between gap-2 border-b px-4 py-2.5">
                        <p className="text-sm font-semibold">
                            Notifications
                            {unread > 0 && (
                                <span className="ml-1.5 font-normal text-muted-foreground">{unread} unread</span>
                            )}
                        </p>
                        <button
                            type="button"
                            disabled={unread === 0}
                            onClick={() => router.post('/notifications/reading', {}, { preserveScroll: true })}
                            className="inline-flex items-center gap-1 rounded px-1.5 py-1 text-xs text-muted-foreground hover:bg-accent hover:text-foreground disabled:pointer-events-none disabled:opacity-40"
                        >
                            <CheckCheck className="size-3.5" /> Mark all read
                        </button>
                        <CloseButton onClose={() => setOpen(false)} className="-mr-2" />
                    </div>
                    <ul className="max-h-[min(28rem,70vh)] overflow-y-auto">
                        {items === null && (
                            <li className="px-4 py-6 text-center text-sm text-muted-foreground">Loading</li>
                        )}
                        {items?.length === 0 && (
                            <li className="px-4 py-8 text-center">
                                <p className="text-sm font-medium">You are all caught up</p>
                                <p className="mt-1 text-xs text-muted-foreground">
                                    Deals handed to you, wins, mentions and overdue tasks show up here.
                                </p>
                            </li>
                        )}
                        {items?.map((item) => (
                            <li key={item.id} className="border-b border-rule last:border-0">
                                <button
                                    type="button"
                                    onClick={() => router.post(`/notifications/${item.id}/reading`)}
                                    className="flex w-full items-start gap-3 px-4 py-3 text-left hover:bg-accent"
                                >
                                    <span
                                        className={cx(
                                            'mt-1.5 size-2 shrink-0 rounded-full',
                                            item.read_at ? 'bg-transparent' : 'bg-primary',
                                        )}
                                    />
                                    <span className="min-w-0 flex-1">
                                        <span className={cx('block text-sm', !item.read_at && 'font-medium')}>
                                            {item.title}
                                        </span>
                                        {(item.body || workspaces > 1) && (
                                            <span className="mt-0.5 line-clamp-2 block text-xs text-muted-foreground">
                                                {workspaces > 1 && (
                                                    <span className="font-medium">{item.workspace}: </span>
                                                )}
                                                {item.body}
                                            </span>
                                        )}
                                        <span className="figure mt-1 block text-[11px] text-muted-foreground">
                                            {ago(item.created_at)}
                                        </span>
                                    </span>
                                </button>
                            </li>
                        ))}
                    </ul>
                    <Link
                        href="/notifications"
                        className="flex items-center justify-center gap-1 border-t px-4 py-2.5 text-sm font-medium text-primary hover:bg-accent"
                    >
                        See all notifications
                    </Link>
                </div>
            )}
        </div>
    );
}

type Theme = 'light' | 'dark' | 'system';

function storedTheme(): Theme {
    if (typeof window === 'undefined') return 'system';
    const saved = window.localStorage.getItem('theme');
    return saved === 'light' || saved === 'dark' ? saved : 'system';
}

function applyTheme(theme: Theme) {
    if (theme === 'system') window.localStorage.removeItem('theme');
    else window.localStorage.setItem('theme', theme);
    const dark = theme === 'dark' || (theme === 'system' && window.matchMedia('(prefers-color-scheme: dark)').matches);
    document.documentElement.classList.toggle('dark', dark);
    window.dispatchEvent(new Event('noria:theme'));
}

function useTheme(): [Theme, (theme: Theme) => void] {
    const [theme, setTheme] = useState<Theme>(storedTheme);

    useEffect(() => {
        const sync = () => setTheme(storedTheme());
        const system = window.matchMedia('(prefers-color-scheme: dark)');
        const follow = () => storedTheme() === 'system' && applyTheme('system');
        window.addEventListener('noria:theme', sync);
        system.addEventListener('change', follow);
        return () => {
            window.removeEventListener('noria:theme', sync);
            system.removeEventListener('change', follow);
        };
    }, []);

    return [theme, applyTheme];
}

const shortcuts: Array<[string[], string]> = [
    [['Ctrl', 'K'], 'Search records and run commands'],
    [['N'], 'Quick add'],
    [['N', 'D'], 'New deal'],
    [['N', 'P'], 'New person'],
    [['N', 'O'], 'New company'],
    [['N', 'T'], 'New task'],
    [['/'], 'Search the list you are on'],
    [['Esc'], 'Close a dialog, menu or search'],
    [['?'], 'Show these shortcuts'],
];

export function ShortcutsDialog() {
    const [open, setOpen] = useState(false);

    useEffect(() => {
        const onKey = (event: globalThis.KeyboardEvent) => {
            if (event.key === '?' && !typing(event.target)) {
                event.preventDefault();
                setOpen((current) => !current);
            }
        };
        const opener = () => setOpen(true);
        document.addEventListener('keydown', onKey);
        window.addEventListener('noria:shortcuts', opener);
        return () => {
            document.removeEventListener('keydown', onKey);
            window.removeEventListener('noria:shortcuts', opener);
        };
    }, []);

    return (
        <Dialog open={open} onClose={() => setOpen(false)} title="Keyboard shortcuts">
            <ul className="-my-1 divide-y">
                {shortcuts.map(([keys, label]) => (
                    <li key={label} className="flex items-center justify-between gap-4 py-2 text-sm">
                        <span>{label}</span>
                        <span className="flex items-center gap-1">
                            {keys.map((key, index) => (
                                <kbd
                                    key={`${key}-${index}`}
                                    className="figure min-w-6 rounded border bg-secondary px-1.5 py-0.5 text-center text-[11px]"
                                >
                                    {key === 'Ctrl' ? modifierKey : key}
                                </kbd>
                            ))}
                        </span>
                    </li>
                ))}
            </ul>
        </Dialog>
    );
}

function AccountMenu({ placement, compact }: { placement: 'up' | 'down'; compact?: boolean }) {
    const { auth, tenant } = useShared();
    const [open, setOpen] = useState(false);
    const [theme, setTheme] = useTheme();
    const root = useRef<HTMLDivElement>(null);

    useEffect(() => router.on('navigate', () => setOpen(false)), []);

    useEffect(() => {
        if (!open) return;
        const close = (event: MouseEvent | globalThis.KeyboardEvent) => {
            if (
                event instanceof globalThis.KeyboardEvent
                    ? event.key === 'Escape'
                    : !root.current?.contains(event.target as Node)
            )
                setOpen(false);
        };
        document.addEventListener('mousedown', close);
        document.addEventListener('keydown', close);
        return () => {
            document.removeEventListener('mousedown', close);
            document.removeEventListener('keydown', close);
        };
    }, [open]);

    const user = auth.user;
    if (!user) return null;

    const item =
        'flex w-full items-center gap-2.5 rounded-md px-2 py-1.5 text-left text-sm text-foreground/90 transition-colors hover:bg-accent hover:text-foreground';
    const themes: Array<{ value: Theme; label: string; icon: typeof Sun }> = [
        { value: 'light', label: 'Light', icon: Sun },
        { value: 'dark', label: 'Dark', icon: Moon },
        { value: 'system', label: 'System', icon: Monitor },
    ];

    return (
        <div ref={root} className="relative">
            <button
                type="button"
                aria-haspopup="menu"
                aria-expanded={open}
                title={compact ? user.name : undefined}
                onClick={() => setOpen(!open)}
                className={cx(
                    'flex items-center gap-2.5 rounded-md text-left transition-colors hover:bg-accent',
                    compact ? 'justify-center p-1 lg:w-full' : 'w-full px-2 py-1.5',
                    open && 'bg-accent',
                )}
            >
                <Avatar user={user} />
                {!compact && (
                    <>
                        <span className="min-w-0 flex-1">
                            <span className="block truncate text-sm font-medium">{user.name}</span>
                            <span className="block truncate text-xs text-muted-foreground">
                                {tenant ? <span className="capitalize">{tenant.role}</span> : user.email}
                            </span>
                        </span>
                        <ChevronsUpDown className="size-4 shrink-0 text-muted-foreground" />
                    </>
                )}
            </button>
            {open && (
                <div
                    role="menu"
                    className={cx(
                        'absolute z-50 w-64 animate-settle rounded-lg border bg-card p-1.5 shadow-xl shadow-black/10',
                        placement === 'up' ? 'bottom-full left-0 mb-2' : 'top-full right-0 mt-2',
                    )}
                >
                    <div className="relative flex items-center gap-3 px-2 pt-1.5 pb-3">
                        <CloseButton onClose={() => setOpen(false)} className="absolute -top-0.5 -right-0.5" />
                        <Avatar user={user} size="lg" />
                        <div className="min-w-0">
                            <p className="truncate text-sm font-semibold">{user.name}</p>
                            <p className="figure truncate text-xs text-muted-foreground">{user.email}</p>
                            {tenant && (
                                <p className="mt-1 truncate text-[11px] text-muted-foreground">
                                    <span className="capitalize">{tenant.role}</span> in {tenant.name}
                                </p>
                            )}
                        </div>
                    </div>
                    <div className="border-t pt-1.5">
                        <Link href="/account" className={item} role="menuitem">
                            <UserRound className="size-4 text-muted-foreground" /> Your account
                        </Link>
                        <Link href="/notifications" className={item} role="menuitem">
                            <Bell className="size-4 text-muted-foreground" /> Notifications
                        </Link>
                        <Link href="/workspaces?all=1" className={item} role="menuitem">
                            <ArrowLeftRight className="size-4 text-muted-foreground" /> Your workspaces
                        </Link>
                        {user.platform_role && (
                            <Link href="/platform/workspaces" className={item} role="menuitem">
                                <ShieldCheck className="size-4 text-muted-foreground" /> Platform
                            </Link>
                        )}
                    </div>
                    <div className="mt-1.5 border-t pt-1.5">
                        <a href="/capture.html" className={item} role="menuitem">
                            <NotebookPen className="size-4 text-muted-foreground" /> Quick capture
                            <span className="ml-auto text-[11px] text-muted-foreground">Offline</span>
                        </a>
                        <button
                            type="button"
                            role="menuitem"
                            className={item}
                            onClick={() => {
                                setOpen(false);
                                window.dispatchEvent(new Event('noria:shortcuts'));
                            }}
                        >
                            <Keyboard className="size-4 text-muted-foreground" /> Keyboard shortcuts
                            <kbd className="figure ml-auto rounded border px-1 text-[10px] text-muted-foreground">
                                ?
                            </kbd>
                        </button>
                        <div className="flex items-center justify-between gap-2 px-2 py-1.5">
                            <span className="text-sm text-foreground/90">Theme</span>
                            <div className="inline-flex rounded-md border p-0.5" role="radiogroup" aria-label="Theme">
                                {themes.map(({ value, label, icon: Icon }) => (
                                    <button
                                        key={value}
                                        type="button"
                                        role="radio"
                                        aria-checked={theme === value}
                                        title={label}
                                        aria-label={label}
                                        onClick={() => setTheme(value)}
                                        className={cx(
                                            'inline-flex size-7 items-center justify-center rounded transition-colors',
                                            theme === value
                                                ? 'bg-secondary text-foreground'
                                                : 'text-muted-foreground hover:text-foreground',
                                        )}
                                    >
                                        <Icon className="size-3.5" />
                                    </button>
                                ))}
                            </div>
                        </div>
                    </div>
                    <div className="mt-1.5 border-t pt-1.5">
                        <Link href="/logout" method="post" as="button" className={item} role="menuitem">
                            <LogOut className="size-4 text-muted-foreground" /> Sign out
                        </Link>
                    </div>
                </div>
            )}
        </div>
    );
}

function ThemeToggle() {
    const [dark, setDark] = useState(() =>
        typeof document === 'undefined' ? false : document.documentElement.classList.contains('dark'),
    );

    useEffect(() => {
        const sync = () => setDark(document.documentElement.classList.contains('dark'));
        window.addEventListener('noria:theme', sync);
        return () => window.removeEventListener('noria:theme', sync);
    }, []);

    return (
        <button
            type="button"
            title={dark ? 'Light theme' : 'Dark theme'}
            aria-label={dark ? 'Light theme' : 'Dark theme'}
            className="rounded-md p-1.5 text-muted-foreground hover:bg-accent hover:text-foreground"
            onClick={() => applyTheme(dark ? 'light' : 'dark')}
        >
            {dark ? <Sun className="size-4" /> : <Moon className="size-4" />}
        </button>
    );
}

function Toasts() {
    const { flash } = usePage();
    const [message, setMessage] = useState<string | null>(null);
    const [undo, setUndo] = useState<string | null>(null);

    useEffect(() => {
        const sent = flash as Record<string, unknown> | undefined;
        if (typeof sent?.toast !== 'string') return;

        const restoration = typeof sent.undo === 'string' ? sent.undo : null;
        setMessage(sent.toast);
        setUndo(restoration);
        const timer = setTimeout(
            () => {
                setMessage(null);
                setUndo(null);
            },
            restoration ? 8000 : 4000,
        );
        return () => clearTimeout(timer);
    }, [flash]);

    if (!message) return null;

    return (
        <div
            role="status"
            className="fixed right-4 bottom-[calc(var(--bottom-inset,0px)+1rem)] left-4 z-50 flex max-w-sm animate-settle items-center gap-3 rounded-md border bg-foreground px-3.5 py-2.5 text-sm text-background shadow-xl sm:left-auto"
        >
            <CheckCircle2 className="size-4 shrink-0 text-success" />
            <span className="flex-1">{message}</span>
            {undo && (
                <button
                    type="button"
                    className="shrink-0 font-semibold underline-offset-2 hover:underline"
                    onClick={() => {
                        setMessage(null);
                        setUndo(null);
                        router.post(undo, {}, { preserveScroll: true });
                    }}
                >
                    Undo
                </button>
            )}
            <CloseButton
                onClose={() => {
                    setMessage(null);
                    setUndo(null);
                }}
                label="Dismiss"
                className="-mr-1.5 text-background/70 hover:bg-white/10 hover:text-background"
            />
        </div>
    );
}

const highlights = [
    {
        icon: KanbanSquare,
        title: 'A board you can drag',
        body: 'Move deals between stages and watch the weighted value follow.',
    },
    {
        icon: Inbox,
        title: 'Every conversation in one place',
        body: 'Email, WhatsApp and SMS land on the contact and deal they belong to.',
    },
    {
        icon: ListChecks,
        title: 'No deal without a next step',
        body: 'Overdue follow-ups surface before a deal goes stale.',
    },
];

const sampleStages = ['Lead', 'Qualified', 'Proposal', 'Negotiation', 'Commitment'];

const sampleWins = [
    { company: 'Mwangaza Supermarkets', deal: 'Store fit-out, 12 branches' },
    { company: 'Tumaini Academy', deal: 'School transport, 2027' },
    { company: 'Umoja Sacco', deal: 'Member insurance cover' },
];

const sampleSteps = ['Call the finance lead', 'Send the revised proposal', 'Demo for the branch managers'];

function between(low: number, high: number): number {
    return low + Math.floor(Math.random() * (high - low + 1));
}

function sampleFigures() {
    let share = 100;
    const stages = sampleStages.map((name, index) => {
        share = index === 0 ? 100 : share * (between(55, 85) / 100);
        return { name, share };
    });
    const win = sampleWins[between(0, sampleWins.length - 1)] as (typeof sampleWins)[number];
    const value = between(80, 900) * 1_000;

    return {
        weighted: between(1_800, 9_600) * 1_000,
        stages,
        win,
        value,
        days: between(9, 48),
        step: sampleSteps[between(0, sampleSteps.length - 1)],
        time: `${between(9, 16)}:${between(0, 1) ? '00' : '30'}`,
    };
}

const shillings = new Intl.NumberFormat('en-KE', { maximumFractionDigits: 0 });

function BrandAside() {
    const [sample] = useState(sampleFigures);
    const peak = Math.max(...sample.stages.map((stage) => stage.share));

    return (
        <aside className="relative hidden overflow-hidden bg-[#001443] text-white lg:block">
            <div
                aria-hidden
                className="pointer-events-none absolute -top-32 -left-24 size-[38rem] animate-glow rounded-full opacity-50 blur-3xl"
                style={{ background: 'radial-gradient(closest-side, #0063FE, transparent)' }}
            />
            <div
                aria-hidden
                className="pointer-events-none absolute -right-24 -bottom-40 size-[34rem] animate-glow rounded-full opacity-35 blur-3xl [animation-delay:-4s]"
                style={{ background: 'radial-gradient(closest-side, #02E9F1, transparent)' }}
            />
            <div
                aria-hidden
                className="pointer-events-none absolute inset-0 opacity-[0.1]"
                style={{
                    backgroundImage:
                        'linear-gradient(to right, rgba(255,255,255,0.7) 1px, transparent 1px), linear-gradient(to bottom, rgba(255,255,255,0.7) 1px, transparent 1px)',
                    backgroundSize: '56px 56px',
                    maskImage: 'radial-gradient(120% 100% at 30% 20%, black, transparent 75%)',
                }}
            />

            <div className="relative z-10 flex h-full flex-col justify-between p-12 xl:p-16">
                <Logo onDark tagline className="h-14 self-start" />

                <div className="relative my-10 h-72" aria-hidden>
                    <div className="absolute top-0 left-0 w-64 -rotate-3 xl:w-72">
                        <div className="animate-float rounded-2xl border border-white/10 bg-white/[0.06] p-5 backdrop-blur-md">
                            <div className="flex items-center justify-between">
                                <span className="text-xs font-medium text-white/55">Weighted pipeline</span>
                                <span className="text-xs text-white/40">this quarter</span>
                            </div>
                            <div className="figure mt-2 text-xl font-medium xl:text-2xl">
                                Ksh {shillings.format(sample.weighted)}
                            </div>
                            <ul className="mt-4 space-y-1.5">
                                {sample.stages.map((stage, index) => (
                                    <li key={stage.name} className="grid grid-cols-[5.5rem_1fr] items-center gap-2">
                                        <span className="text-[11px] text-white/50">{stage.name}</span>
                                        <span className="h-1.5 rounded-full bg-white/10">
                                            <span
                                                className="block h-full rounded-full"
                                                style={{
                                                    width: `${(stage.share / peak) * 100}%`,
                                                    background: `color-mix(in oklch, #02E9F1 ${100 - index * 18}%, #0063FE)`,
                                                }}
                                            />
                                        </span>
                                    </li>
                                ))}
                            </ul>
                        </div>
                    </div>

                    <div className="absolute top-24 right-0 w-64 rotate-[4deg] xl:w-72">
                        <div className="animate-float rounded-2xl border border-white/10 bg-white/[0.06] p-5 backdrop-blur-md [animation-delay:-2.5s]">
                            <div className="flex items-center justify-between">
                                <span className="text-xs font-medium text-white/55">Deal won</span>
                                <span className="rounded-sm bg-[#3DF0FE]/15 px-2 py-0.5 text-xs font-semibold text-[#7DF3FF]">
                                    Won
                                </span>
                            </div>
                            <div className="mt-3 flex items-center gap-3">
                                <span className="flex size-9 shrink-0 items-center justify-center rounded-xl bg-[#0063FE]/25 text-[#7DB8FF]">
                                    <Trophy className="size-4" />
                                </span>
                                <div className="min-w-0">
                                    <div className="truncate text-sm font-semibold">{sample.win.company}</div>
                                    <div className="truncate text-xs text-white/50">{sample.win.deal}</div>
                                </div>
                            </div>
                            <div className="mt-4 flex items-end justify-between gap-3 border-t border-white/10 pt-3">
                                <span className="figure text-base">Ksh {shillings.format(sample.value)}</span>
                                <span className="text-right text-[11px] leading-tight text-white/50">
                                    Won in {sample.days} days
                                </span>
                            </div>
                        </div>
                    </div>

                    <div className="absolute bottom-0 left-10 xl:left-16">
                        <div className="flex animate-float items-center gap-2.5 rounded-full border border-white/10 bg-white/[0.07] py-2 pr-4 pl-2 backdrop-blur-md [animation-delay:-5s]">
                            <span className="flex size-7 items-center justify-center rounded-full bg-[#02E9F1]/15 text-[#7DF3FF]">
                                <CalendarClock className="size-3.5" />
                            </span>
                            <span className="text-xs">
                                <span className="text-white/50">Next step, {sample.time}</span>
                                <span className="ml-2 font-medium">{sample.step}</span>
                            </span>
                        </div>
                    </div>
                </div>

                <div className="max-w-md">
                    <p className="font-display text-4xl leading-[1.08] font-semibold tracking-tight xl:text-[2.75rem]">
                        Every deal, contact and follow-up in one place.
                    </p>
                    <p className="mt-4 text-[15px] leading-relaxed text-white/60">
                        See what's moving, what's stuck and what to do next, with every conversation beside the deal it
                        belongs to.
                    </p>
                    <ul className="mt-8 space-y-4">
                        {highlights.map((item) => (
                            <li key={item.title} className="flex gap-3.5">
                                <span className="mt-0.5 flex size-8 shrink-0 items-center justify-center rounded-lg border border-white/10 bg-white/5 text-[#7DB8FF]">
                                    <item.icon className="size-4" />
                                </span>
                                <div>
                                    <div className="text-sm font-semibold">{item.title}</div>
                                    <div className="text-sm text-white/55">{item.body}</div>
                                </div>
                            </li>
                        ))}
                    </ul>
                </div>
            </div>
        </aside>
    );
}

export function GuestLayout({ children }: { children: ReactNode }) {
    return (
        <div className="grid min-h-dvh bg-background lg:grid-cols-[minmax(0,1.1fr)_minmax(0,1fr)]">
            <BrandAside />
            <main className="flex flex-col px-6 py-8 sm:px-12">
                <div className="lg:hidden">
                    <Logo className="h-8" />
                </div>
                <div className="flex flex-1 items-center">
                    <div className="mx-auto w-full max-w-sm py-10">{children}</div>
                </div>
                <p className="text-center text-xs text-muted-foreground">
                    &copy; {new Date().getFullYear()} Noria Technologies
                </p>
            </main>
        </div>
    );
}

interface PlatformTotals {
    workspaces: number;
    active: number;
    suspended: number;
    closing: number;
    people: number;
    seats: number;
}

export function PlatformLayout({ children }: { children: ReactNode }) {
    const { url, props } = usePage();
    const totals = props.totals as PlatformTotals | undefined;
    const current = url.split('?')[0] ?? '';
    const tabs = [
        { label: 'Workspaces', href: '/platform/workspaces' },
        { label: 'People', href: '/platform/people' },
    ];

    return (
        <div className="min-h-dvh bg-background">
            <header className="border-b bg-card">
                <div className="mx-auto flex h-14 max-w-7xl items-center gap-4 px-4 sm:px-6">
                    <Logo className="h-7" />
                    <span className="flex items-center gap-1.5 text-sm font-semibold">
                        <ShieldCheck className="size-4 text-primary" /> Platform
                    </span>
                    <nav className="flex gap-1">
                        {tabs.map((tab) => (
                            <Link
                                key={tab.href}
                                href={tab.href}
                                className={cx(
                                    'rounded-md px-3 py-1.5 text-sm',
                                    current === tab.href
                                        ? 'bg-secondary font-medium'
                                        : 'text-muted-foreground hover:bg-accent hover:text-foreground',
                                )}
                            >
                                {tab.label}
                            </Link>
                        ))}
                    </nav>
                    <div className="ml-auto flex items-center gap-1">
                        <Link
                            href="/workspaces?all=1"
                            className="rounded-md px-3 py-1.5 text-sm text-muted-foreground hover:bg-accent hover:text-foreground"
                        >
                            Your workspaces
                        </Link>
                        <AccountMenu placement="down" compact />
                    </div>
                </div>
            </header>
            <main className="mx-auto max-w-7xl space-y-6 px-4 py-6 sm:px-6">
                {totals && (
                    <ReadoutGrid columns={6}>
                        <Readout label="Workspaces" value={totals.workspaces} />
                        <Readout label="Active" value={totals.active} tone="success" />
                        <Readout
                            label="Suspended"
                            value={totals.suspended}
                            tone={totals.suspended ? 'warning' : undefined}
                        />
                        <Readout
                            label="Closing"
                            value={totals.closing}
                            tone={totals.closing ? 'destructive' : undefined}
                        />
                        <Readout label="People" value={totals.people} />
                        <Readout label="Seats" value={totals.seats} />
                    </ReadoutGrid>
                )}
                {children}
            </main>
            <Toasts />
            <ShortcutsDialog />
        </div>
    );
}

export function PortalGuestLayout({ children }: { children: ReactNode }) {
    const brand = (usePage().props.brand as WorkspaceBrand | undefined) ?? {
        name: 'Noria CRM',
        color: null,
        logo: null,
    };

    return (
        <div
            style={brandStyle(brand)}
            className="grid min-h-dvh bg-background lg:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]"
        >
            <aside className="relative isolate hidden overflow-hidden bg-[var(--brand)] p-12 text-[var(--brand-ink)] lg:flex lg:flex-col">
                <div className="absolute -top-40 -right-32 -z-10 size-[34rem] rounded-full bg-white/12 blur-3xl" />
                <div className="absolute -bottom-48 -left-32 -z-10 size-[30rem] rounded-full bg-black/15 blur-3xl" />
                <div className="absolute inset-0 -z-10 bg-[linear-gradient(to_right,rgb(255_255_255/0.07)_1px,transparent_1px),linear-gradient(to_bottom,rgb(255_255_255/0.07)_1px,transparent_1px)] [mask-image:radial-gradient(ellipse_at_top_left,black_10%,transparent_70%)] bg-[size:48px_48px]" />
                {brand.logo ? (
                    <img
                        src={brand.logo}
                        alt={brand.name}
                        className="h-12 w-auto max-w-56 self-start rounded-lg bg-white/95 object-contain p-2"
                    />
                ) : (
                    <span className="font-display text-xl font-semibold">{brand.name}</span>
                )}
                <div className="my-auto max-w-md space-y-4">
                    <p className="text-xs font-semibold tracking-[0.18em] uppercase opacity-80">Partner portal</p>
                    <h2 className="font-display text-5xl leading-[1.05] font-semibold tracking-tight text-balance">
                        Your deals and commission with {brand.name}
                    </h2>
                    <p className="text-lg leading-relaxed opacity-85">
                        Register new deals, follow each one through to won, and see what you have earned.
                    </p>
                </div>
                <p className="text-xs opacity-70">
                    &copy; {new Date().getFullYear()} {brand.name}
                </p>
            </aside>
            <main className="relative isolate flex flex-col px-6 py-8 sm:px-12">
                <div className="pointer-events-none absolute inset-0 -z-10 overflow-hidden lg:hidden">
                    <div className="absolute -top-40 -left-32 size-[30rem] rounded-full bg-[color-mix(in_oklab,var(--brand)_20%,transparent)] blur-3xl" />
                </div>
                <div className="lg:hidden">
                    <WorkspaceMark brand={brand} className={brand.logo ? 'h-10' : 'size-10 text-base'} />
                </div>
                <div className="flex flex-1 items-center">
                    <div className="mx-auto w-full max-w-sm py-10">{children}</div>
                </div>
                <div className="flex justify-center">
                    <PoweredBy />
                </div>
            </main>
        </div>
    );
}

function daysUntil(instant: string | null): number | null {
    if (!instant) return null;
    const ms = new Date(instant).getTime() - Date.now();
    return Math.max(0, Math.ceil(ms / 86_400_000));
}

function SubscriptionBanner({ tenant }: { tenant: SharedProps['tenant'] }) {
    if (!tenant) return null;
    if (tenant.subscription_status === 'trial') {
        const left = daysUntil(tenant.trial_ends_at);
        return (
            <div className="flex flex-wrap items-center justify-between gap-2 border-b bg-primary/5 px-4 py-2 text-xs sm:px-6">
                <span>
                    You are on a <strong className="font-medium capitalize">{tenant.plan}</strong> 14-day trial
                    {left !== null ? ` (${left} ${left === 1 ? 'day' : 'days'} left)` : ''}. AI usage is capped at Ksh
                    200 unless you add your own key.
                </span>
                <Link href="/settings/billing" className="font-medium text-primary underline-offset-4 hover:underline">
                    Manage billing
                </Link>
            </div>
        );
    }
    if (tenant.subscription_status === 'grace') {
        const left = daysUntil(tenant.grace_ends_at);
        return (
            <div className="flex flex-wrap items-center justify-between gap-2 border-b border-warning/40 bg-warning/10 px-4 py-2 text-xs sm:px-6">
                <span>
                    Your billing period has ended. This workspace is in its 5-day grace period
                    {left !== null ? ` (${left} ${left === 1 ? 'day' : 'days'} before suspension)` : ''}.
                </span>
                <Link href="/settings/billing" className="font-medium text-foreground underline underline-offset-4">
                    Renew in Billing
                </Link>
            </div>
        );
    }
    return null;
}

export function SettingsTabs({ current }: { current: string }) {
    const { tenant } = useShared();
    const features = tenant?.features;
    const nav = useRef<HTMLElement>(null);
    const tabs = [
        { key: 'workspace', label: 'Workspace', href: '/settings/workspace', show: true },
        { key: 'billing', label: 'Billing', href: '/settings/billing', show: true },
        {
            key: 'pipelines',
            label: 'Pipelines',
            href: '/settings/pipelines',
            show: !features || Boolean(features.deals),
        },
        { key: 'fields', label: 'Fields', href: '/settings/fields', show: true },
        { key: 'objects', label: 'Records', href: '/settings/records', show: !features || Boolean(features.records) },
        { key: 'access', label: 'Access', href: '/settings/access', show: true },
        {
            key: 'templates',
            label: 'Templates',
            href: '/settings/templates',
            show: !features || Boolean(features.email || features.whatsapp || features.sms),
        },
        { key: 'forms', label: 'Forms', href: '/settings/forms', show: !features || Boolean(features.forms) },
        { key: 'agents', label: 'Agents', href: '/settings/agents', show: !features || Boolean(features.agents) },
        {
            key: 'knowledge',
            label: 'Knowledge',
            href: '/settings/knowledge',
            show: !features || Boolean(features.knowledge),
        },
        { key: 'imports', label: 'Imports', href: '/settings/imports', show: true },
        { key: 'trash', label: 'Deleted', href: '/settings/deleted', show: true },
    ].filter((tab) => tab.show);

    useEffect(() => {
        nav.current?.querySelector<HTMLElement>('[aria-current="page"]')?.scrollIntoView({
            inline: 'center',
            block: 'nearest',
        });
    }, [current]);

    return (
        <div className="relative -mx-4 sm:mx-0">
            <nav
                ref={nav}
                className="flex gap-1 overflow-x-auto border-b px-4 [scrollbar-width:none] sm:px-0 [&::-webkit-scrollbar]:hidden"
            >
                {tabs.map((tab) => (
                    <Link
                        key={tab.key}
                        href={tab.href}
                        aria-current={tab.key === current ? 'page' : undefined}
                        className={cx(
                            '-mb-px shrink-0 border-b-2 px-3 py-2 text-sm whitespace-nowrap transition-colors',
                            tab.key === current
                                ? 'border-primary font-medium text-foreground'
                                : 'border-transparent text-muted-foreground hover:text-foreground',
                        )}
                    >
                        {tab.label}
                    </Link>
                ))}
            </nav>
            <div
                aria-hidden
                className="pointer-events-none absolute inset-y-0 right-0 w-8 bg-gradient-to-l from-card to-transparent sm:hidden"
            />
        </div>
    );
}

export function PortalLayout({ children }: { children: ReactNode }) {
    const portal = usePage().props.portal as
        | { workspace: string; slug: string; partner: string; name: string }
        | undefined;

    const brand = (usePage().props.portal_brand as WorkspaceBrand | undefined) ?? {
        name: portal?.workspace ?? '',
        color: null,
        logo: null,
    };

    return (
        <div style={brandStyle(brand)} className="min-h-dvh bg-background">
            <div className="h-1 bg-[var(--brand)]" />
            <header className="border-b bg-card">
                <div className="mx-auto flex h-14 max-w-6xl items-center gap-3 px-4">
                    <WorkspaceMark brand={brand} className={brand.logo ? 'h-8' : 'size-8 rounded-lg text-xs'} />
                    <div className="min-w-0 flex-1">
                        <p className="truncate text-sm font-semibold">{portal?.workspace} partner portal</p>
                        <p className="truncate text-xs text-muted-foreground">
                            {portal?.partner} - {portal?.name}
                        </p>
                    </div>
                    <ThemeToggle />
                    {portal && (
                        <Link
                            href={`/p/${portal.slug}/logout`}
                            method="post"
                            as="button"
                            title="Sign out"
                            className="rounded-md p-1.5 text-muted-foreground hover:bg-accent hover:text-foreground"
                        >
                            <LogOut className="size-4" />
                        </Link>
                    )}
                </div>
            </header>
            <main className="mx-auto max-w-6xl">{children}</main>
            <footer className="flex justify-center py-8">
                <PoweredBy />
            </footer>
            <Toasts />
        </div>
    );
}
