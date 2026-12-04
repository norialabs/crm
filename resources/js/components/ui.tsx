import { Link } from '@inertiajs/react';
import { ArrowLeft, ArrowRight, Check, ChevronDown, Ellipsis, LoaderCircle, Search, X } from 'lucide-react';
import {
    type ButtonHTMLAttributes,
    type ComponentType,
    type InputHTMLAttributes,
    type ReactNode,
    type SelectHTMLAttributes,
    type TextareaHTMLAttributes,
    forwardRef,
    useEffect,
    useId,
    useMemo,
    useRef,
    useState,
} from 'react';
import { createPortal } from 'react-dom';
import { initials } from '@/lib/format';
import type { Choice, DealStatus, Paginated } from '@/types';

export function cx(...classes: Array<string | false | null | undefined>): string {
    return classes.filter(Boolean).join(' ');
}

type Tone = 'primary' | 'secondary' | 'ghost' | 'danger';

const tones: Record<Tone, string> = {
    primary: 'bg-primary text-primary-foreground hover:bg-primary/90 border-transparent',
    secondary: 'bg-card text-foreground hover:bg-accent border-input',
    ghost: 'bg-transparent text-foreground hover:bg-accent border-transparent',
    danger: 'bg-destructive text-white hover:bg-destructive/90 border-transparent',
};

interface ButtonProps extends ButtonHTMLAttributes<HTMLButtonElement> {
    tone?: Tone;
    size?: 'sm' | 'md';
    icon?: ReactNode;
    iconAfter?: ReactNode;
    loading?: boolean;
}

const buttonBase =
    'inline-flex shrink-0 items-center justify-center gap-1.5 rounded-md border font-medium whitespace-nowrap transition-colors duration-150 [&_svg]:size-4 [&_svg]:shrink-0';

function buttonSize(size: 'sm' | 'md') {
    return size === 'sm' ? 'h-8 px-2.5 text-xs [&_svg]:size-3.5' : 'h-11 px-3.5 text-sm sm:h-10';
}

export const Button = forwardRef<HTMLButtonElement, ButtonProps>(function Button(
    {
        tone = 'secondary',
        size = 'md',
        icon,
        iconAfter,
        loading,
        className,
        children,
        disabled,
        type = 'button',
        ...props
    },
    ref,
) {
    const spinner = <LoaderCircle className="animate-spin" />;

    return (
        <button
            ref={ref}
            type={type}
            disabled={disabled || loading}
            aria-busy={loading || undefined}
            className={cx(
                buttonBase,
                'disabled:pointer-events-none disabled:opacity-50',
                buttonSize(size),
                tones[tone],
                className,
            )}
            {...props}
        >
            {loading && !iconAfter ? spinner : icon}
            {children}
            {loading && iconAfter ? spinner : iconAfter}
        </button>
    );
});

export function ButtonLink({
    href,
    tone = 'secondary',
    size = 'md',
    icon,
    iconAfter,
    children,
    className,
    download,
}: {
    href: string;
    tone?: Tone;
    size?: 'sm' | 'md';
    icon?: ReactNode;
    iconAfter?: ReactNode;
    children: ReactNode;
    className?: string;
    download?: boolean;
}) {
    const classes = cx(buttonBase, buttonSize(size), tones[tone], className);

    if (download) {
        return (
            <a href={href} download className={classes}>
                {icon}
                {children}
                {iconAfter}
            </a>
        );
    }

    return (
        <Link href={href} className={classes}>
            {icon}
            {children}
            {iconAfter}
        </Link>
    );
}

export function ConfirmButton({
    onConfirm,
    children,
    icon,
    confirmLabel = 'Confirm',
    size = 'sm',
    disabled,
    'aria-label': label,
}: {
    onConfirm: () => void;
    children?: ReactNode;
    icon?: ReactNode;
    'aria-label'?: string;
    confirmLabel?: string;
    size?: 'sm' | 'md';
    disabled?: boolean;
}) {
    const [armed, setArmed] = useState(false);

    useEffect(() => {
        if (!armed) return;
        const timer = setTimeout(() => setArmed(false), 3500);
        return () => clearTimeout(timer);
    }, [armed]);

    return (
        <Button
            size={size}
            tone={armed ? 'danger' : 'ghost'}
            icon={icon}
            disabled={disabled}
            aria-label={label}
            onClick={() => (armed ? onConfirm() : setArmed(true))}
        >
            {armed ? confirmLabel : children}
        </Button>
    );
}

const control =
    'w-full rounded-md border border-input bg-card px-3 text-sm text-foreground placeholder:text-muted-foreground/70 transition-[border-color,box-shadow] focus:border-ring focus:outline-none focus:ring-3 focus:ring-ring/15 disabled:opacity-60';

export const Input = forwardRef<
    HTMLInputElement,
    InputHTMLAttributes<HTMLInputElement> & { dense?: boolean; placeholder: string }
>(function Input({ className, dense, ...props }, ref) {
    return <input ref={ref} className={cx(control, dense ? 'h-8' : 'h-11 sm:h-10', className)} {...props} />;
});

export function PasswordInput(props: Omit<InputHTMLAttributes<HTMLInputElement>, 'type'> & { placeholder: string }) {
    const [visible, setVisible] = useState(false);

    return (
        <div className="relative">
            <Input {...props} type={visible ? 'text' : 'password'} className="pr-16" />
            <button
                type="button"
                onClick={() => setVisible(!visible)}
                aria-pressed={visible}
                className="absolute top-1/2 right-2 -translate-y-1/2 rounded px-2 py-1 text-xs font-medium text-muted-foreground hover:bg-accent hover:text-foreground"
            >
                {visible ? 'Hide' : 'Show'}
            </button>
        </div>
    );
}

export const Textarea = forwardRef<
    HTMLTextAreaElement,
    TextareaHTMLAttributes<HTMLTextAreaElement> & { placeholder: string }
>(function Textarea({ className, rows = 3, ...props }, ref) {
    return (
        <textarea
            ref={ref}
            rows={rows}
            className={cx(control, 'resize-y py-2 leading-relaxed', className)}
            {...props}
        />
    );
});

export function Select({
    className,
    children,
    dense,
    ...props
}: SelectHTMLAttributes<HTMLSelectElement> & { dense?: boolean }) {
    return (
        <div className="relative">
            <select
                className={cx(control, 'appearance-none pr-9', dense ? 'h-8' : 'h-11 sm:h-10', className)}
                {...props}
            >
                {children}
            </select>
            <ChevronDown className="pointer-events-none absolute top-1/2 right-3 size-4 -translate-y-1/2 text-muted-foreground" />
        </div>
    );
}

export function Field({
    label,
    error,
    hint,
    children,
    className,
}: {
    label: string;
    error?: string;
    hint?: ReactNode;
    children: ReactNode;
    className?: string;
}) {
    return (
        <label className={cx('flex flex-col gap-1.5', className)}>
            <span className="text-xs font-medium text-muted-foreground">{label}</span>
            {children}
            {error ? (
                <span className="text-xs text-destructive">{error}</span>
            ) : hint ? (
                <span className="text-xs text-muted-foreground">{hint}</span>
            ) : null}
        </label>
    );
}

export function FieldAction({ children }: { children: ReactNode }) {
    return (
        <div className="flex flex-col gap-1.5">
            <span aria-hidden className="invisible text-xs select-none">
                &nbsp;
            </span>
            <div className="flex gap-2">{children}</div>
        </div>
    );
}

export function Combobox({
    choices,
    value,
    onChange,
    placeholder = 'None',
    allowEmpty = true,
    invalid,
}: {
    choices: Choice[];
    value: string | null;
    onChange: (value: string | null) => void;
    placeholder?: string;
    allowEmpty?: boolean;
    invalid?: boolean;
}) {
    const [open, setOpen] = useState(false);
    const [query, setQuery] = useState('');
    const [cursor, setCursor] = useState(0);
    const root = useRef<HTMLDivElement>(null);
    const listId = useId();

    const selected = choices.find((choice) => choice.id === value) ?? null;

    const matches = useMemo(() => {
        const needle = query.trim().toLowerCase();
        const filtered = needle
            ? choices.filter(
                  (choice) =>
                      choice.label.toLowerCase().includes(needle) || choice.hint?.toLowerCase().includes(needle),
              )
            : choices;
        return filtered.slice(0, 80);
    }, [choices, query]);

    useEffect(() => {
        if (!open) return;
        const close = (event: MouseEvent) => {
            if (!root.current?.contains(event.target as Node)) setOpen(false);
        };
        document.addEventListener('mousedown', close);
        return () => document.removeEventListener('mousedown', close);
    }, [open]);

    const pick = (choice: Choice | null) => {
        onChange(choice?.id ?? null);
        setOpen(false);
        setQuery('');
    };

    return (
        <div ref={root} className="relative">
            <button
                type="button"
                aria-expanded={open}
                aria-controls={listId}
                onClick={() => {
                    setOpen(!open);
                    setCursor(0);
                }}
                className={cx(
                    control,
                    'flex h-11 items-center justify-between gap-2 text-left sm:h-10',
                    invalid && 'border-destructive',
                )}
            >
                <span className={cx('truncate', !selected && 'text-muted-foreground')}>
                    {selected ? selected.label : placeholder}
                </span>
                <ChevronDown className="size-4 shrink-0 text-muted-foreground" />
            </button>
            {open && (
                <div className="absolute z-40 mt-1 w-full min-w-64 animate-settle overflow-hidden rounded-md border bg-card shadow-lg shadow-black/5">
                    <div className="flex items-center gap-2 border-b px-3">
                        <Search className="size-4 text-muted-foreground" />
                        <input
                            autoFocus
                            value={query}
                            onChange={(event) => {
                                setQuery(event.target.value);
                                setCursor(0);
                            }}
                            onKeyDown={(event) => {
                                if (event.key === 'ArrowDown') {
                                    event.preventDefault();
                                    setCursor((position) => Math.min(position + 1, matches.length - 1));
                                } else if (event.key === 'ArrowUp') {
                                    event.preventDefault();
                                    setCursor((position) => Math.max(position - 1, 0));
                                } else if (event.key === 'Enter') {
                                    event.preventDefault();
                                    if (matches[cursor]) pick(matches[cursor]);
                                } else if (event.key === 'Escape') {
                                    setOpen(false);
                                }
                            }}
                            placeholder="Search"
                            className="h-10 w-full bg-transparent text-sm outline-none"
                        />
                    </div>
                    <ul id={listId} role="listbox" className="max-h-64 overflow-y-auto py-1">
                        {allowEmpty && (
                            <li>
                                <button
                                    type="button"
                                    onClick={() => pick(null)}
                                    className="flex w-full items-center gap-2 px-3 py-1.5 text-left text-sm text-muted-foreground hover:bg-accent"
                                >
                                    <X className="size-3.5" /> {placeholder}
                                </button>
                            </li>
                        )}
                        {matches.map((choice, index) => (
                            <li key={choice.id} role="option" aria-selected={choice.id === value}>
                                <button
                                    type="button"
                                    onMouseEnter={() => setCursor(index)}
                                    onClick={() => pick(choice)}
                                    className={cx(
                                        'flex w-full items-center justify-between gap-3 px-3 py-1.5 text-left text-sm',
                                        index === cursor && 'bg-accent',
                                    )}
                                >
                                    <span className="truncate">
                                        {choice.label}
                                        {choice.hint && (
                                            <span className="ml-2 text-xs text-muted-foreground">{choice.hint}</span>
                                        )}
                                    </span>
                                    {choice.id === value && <Check className="size-3.5 text-primary" />}
                                </button>
                            </li>
                        ))}
                        {matches.length === 0 && (
                            <li className="px-3 py-2 text-sm text-muted-foreground">No matches</li>
                        )}
                    </ul>
                </div>
            )}
        </div>
    );
}

export function Panel({
    title,
    actions,
    children,
    className,
    flush,
    note,
}: {
    title?: ReactNode;
    actions?: ReactNode;
    children: ReactNode;
    className?: string;
    flush?: boolean;
    note?: ReactNode;
}) {
    return (
        <section className={cx('rounded-lg border bg-card', className)}>
            {(title || actions) && (
                <header className="flex min-h-11 items-center justify-between gap-3 border-b px-4 py-2">
                    <div className="flex items-baseline gap-2">
                        <h2 className="text-sm font-semibold">{title}</h2>
                        {note && <span className="text-xs text-muted-foreground">{note}</span>}
                    </div>
                    {actions && <div className="flex items-center gap-1.5">{actions}</div>}
                </header>
            )}
            <div className={flush ? '' : 'p-4'}>{children}</div>
        </section>
    );
}

export function Readout({
    label,
    value,
    detail,
    tone,
}: {
    label: string;
    value: ReactNode;
    detail?: ReactNode;
    tone?: 'success' | 'warning' | 'destructive';
}) {
    return (
        <div className="flex flex-col gap-1 bg-card px-4 py-3">
            <span className="eyebrow">{label}</span>
            <span
                className={cx(
                    'figure animate-settle text-xl font-medium',
                    tone === 'success' && 'text-success',
                    tone === 'warning' && 'text-warning',
                    tone === 'destructive' && 'text-destructive',
                )}
            >
                {value}
            </span>
            {detail && <span className="text-xs text-muted-foreground">{detail}</span>}
        </div>
    );
}

export function ReadoutGrid({ children, columns = 4 }: { children: ReactNode; columns?: 2 | 3 | 4 | 5 | 6 }) {
    const grid = {
        2: 'sm:grid-cols-2',
        3: 'sm:grid-cols-3',
        4: 'sm:grid-cols-2 lg:grid-cols-4',
        5: 'sm:grid-cols-3 lg:grid-cols-5',
        6: 'sm:grid-cols-3 lg:grid-cols-6',
    }[columns];

    return <div className={cx('grid gap-px overflow-hidden rounded-lg border bg-border', grid)}>{children}</div>;
}

const badgeTones = {
    neutral: 'bg-muted text-muted-foreground',
    primary: 'bg-primary/10 text-primary',
    success: 'bg-success/12 text-success',
    warning: 'bg-warning/14 text-warning',
    destructive: 'bg-destructive/10 text-destructive',
} as const;

export function Badge({ tone = 'neutral', children }: { tone?: keyof typeof badgeTones; children: ReactNode }) {
    return (
        <span
            className={cx(
                'inline-flex h-5 max-w-full items-center truncate rounded-sm px-1.5 text-[11px] font-medium whitespace-nowrap capitalize',
                badgeTones[tone],
            )}
        >
            {children}
        </span>
    );
}

export function Avatar({ name, size = 'md' }: { name: string; size?: 'sm' | 'md' }) {
    return (
        <span
            title={name}
            className={cx(
                'inline-flex shrink-0 items-center justify-center rounded-full bg-secondary font-medium text-muted-foreground',
                size === 'sm' ? 'size-5 text-[9px]' : 'size-7 text-[11px]',
            )}
        >
            {initials(name)}
        </span>
    );
}

export function PageHeader({
    title,
    eyebrow,
    actions,
    children,
}: {
    title: ReactNode;
    eyebrow?: ReactNode;
    actions?: ReactNode;
    children?: ReactNode;
}) {
    return (
        <header className="flex flex-col gap-3 border-b bg-card/60 px-4 py-4 sm:px-6">
            <div className="flex flex-wrap items-end justify-between gap-3">
                <div className="flex min-w-0 flex-col gap-1">
                    {eyebrow && <span className="eyebrow">{eyebrow}</span>}
                    <h1 className="truncate font-display text-2xl font-semibold">{title}</h1>
                </div>
                {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
            </div>
            {children}
        </header>
    );
}

export function Empty({ title, children }: { title: string; children?: ReactNode }) {
    return (
        <div className="flex flex-col items-center gap-1.5 px-6 py-10 text-center">
            <p className="text-sm font-medium">{title}</p>
            {children && <div className="max-w-sm text-sm text-muted-foreground">{children}</div>}
        </div>
    );
}

export function Dialog({
    open,
    onClose,
    title,
    children,
    side,
    wide,
}: {
    open: boolean;
    onClose: () => void;
    title: string;
    children: ReactNode;
    side?: boolean;
    wide?: boolean;
}) {
    const ref = useRef<HTMLDialogElement>(null);

    useEffect(() => {
        const dialog = ref.current;
        if (!dialog) return;
        if (open && !dialog.open) {
            dialog.showModal();
            dialog
                .querySelector<HTMLElement>(
                    'input:not([type=hidden]):not([type=checkbox]):not([type=radio]):not([disabled]), textarea:not([disabled])',
                )
                ?.focus();
        }
        if (!open && dialog.open) dialog.close();
    }, [open]);

    return (
        <dialog
            ref={ref}
            onClose={onClose}
            onClick={(event) => event.target === ref.current && onClose()}
            className={cx(
                'm-0 max-h-dvh bg-card p-0 text-foreground shadow-2xl backdrop:bg-transparent',
                side
                    ? 'ml-auto h-dvh w-full max-w-xl animate-slide-in border-l'
                    : cx(
                          'mx-auto mt-[8vh] w-[calc(100%-2rem)] animate-settle rounded-lg border',
                          wide ? 'max-w-3xl' : 'max-w-lg',
                      ),
            )}
        >
            {open && (
                <div className={cx('flex flex-col', side && 'h-full')}>
                    <header className="flex h-12 shrink-0 items-center justify-between border-b px-4">
                        <h2 className="text-sm font-semibold">{title}</h2>
                        <Button size="sm" tone="ghost" onClick={onClose} aria-label="Close">
                            <X className="size-4" />
                        </Button>
                    </header>
                    <div className={cx('p-4', side && 'flex-1 overflow-y-auto')}>{children}</div>
                </div>
            )}
        </dialog>
    );
}

export function Pagination<T>({ page }: { page: Paginated<T> }) {
    if (page.last_page <= 1) return null;

    return (
        <nav className="flex items-center justify-between border-t px-4 py-2 text-xs text-muted-foreground">
            <span className="figure">
                {page.from}-{page.to} of {page.total}
            </span>
            <div className="flex gap-1.5">
                {page.prev_page_url && (
                    <ButtonLink size="sm" href={page.prev_page_url} icon={<ArrowLeft />}>
                        Previous
                    </ButtonLink>
                )}
                {page.next_page_url && (
                    <ButtonLink size="sm" href={page.next_page_url} iconAfter={<ArrowRight />}>
                        Next
                    </ButtonLink>
                )}
            </div>
        </nav>
    );
}

export function Segmented<T extends string>({
    options,
    value,
    onChange,
}: {
    options: Array<{ value: T; label: string }>;
    value: T;
    onChange: (value: T) => void;
}) {
    return (
        <div className="inline-flex h-11 shrink-0 rounded-md border bg-card p-0.5 sm:h-10">
            {options.map((option) => (
                <button
                    key={option.value}
                    type="button"
                    onClick={() => onChange(option.value)}
                    className={cx(
                        'rounded-sm px-3 text-xs font-medium whitespace-nowrap transition-colors',
                        option.value === value
                            ? 'bg-secondary text-foreground'
                            : 'text-muted-foreground hover:text-foreground',
                    )}
                >
                    {option.label}
                </button>
            ))}
        </div>
    );
}

export function Table({ children, nowrap }: { children: ReactNode; nowrap?: boolean }) {
    return (
        <div className="overflow-x-auto">
            <table className={cx('w-full text-sm', nowrap && '[&_td]:whitespace-nowrap [&_th]:whitespace-nowrap')}>
                {children}
            </table>
        </div>
    );
}

export function Th({ children, align = 'left' }: { children?: ReactNode; align?: 'left' | 'right' }) {
    return (
        <th
            className={cx(
                'h-9 border-b px-4 text-[11px] font-medium tracking-wide whitespace-nowrap text-muted-foreground uppercase',
                align === 'right' ? 'text-right' : 'text-left',
            )}
        >
            {children}
        </th>
    );
}

export function Td({
    children,
    align = 'left',
    className,
}: {
    children?: ReactNode;
    align?: 'left' | 'right';
    className?: string;
}) {
    return (
        <td className={cx('h-11 border-b border-rule px-4', align === 'right' && 'text-right', className)}>
            {children}
        </td>
    );
}

export function StatusBadge({ status }: { status: DealStatus }) {
    const tone = status === 'won' ? 'success' : status === 'lost' ? 'destructive' : 'primary';
    return <Badge tone={tone}>{status}</Badge>;
}

export interface RowAction {
    label: string;
    icon?: ComponentType<{ className?: string }>;
    href?: string;
    external?: boolean;
    onSelect?: () => void;
    destructive?: boolean;
    confirm?: { title: string; description?: string; confirmLabel?: string };
    disabledReason?: string | null;
}

export type MaybeAction = RowAction | null | false | undefined | '';

export function RowActions({
    actions,
    label = 'Actions',
    variant = 'row',
}: {
    actions: readonly MaybeAction[];
    label?: string;
    variant?: 'row' | 'page';
}) {
    const present = actions.filter((action): action is RowAction => Boolean(action));
    const [place, setPlace] = useState<{ top: number; right: number; up: boolean } | null>(null);
    const [confirming, setConfirming] = useState<RowAction | null>(null);
    const trigger = useRef<HTMLButtonElement>(null);
    const menu = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (!place) return;
        const close = () => setPlace(null);
        const outside = (event: MouseEvent) => {
            const target = event.target as Node;
            if (!menu.current?.contains(target) && !trigger.current?.contains(target)) close();
        };
        const escape = (event: KeyboardEvent) => event.key === 'Escape' && close();
        document.addEventListener('mousedown', outside);
        document.addEventListener('keydown', escape);
        window.addEventListener('scroll', close, true);
        window.addEventListener('resize', close);
        return () => {
            document.removeEventListener('mousedown', outside);
            document.removeEventListener('keydown', escape);
            window.removeEventListener('scroll', close, true);
            window.removeEventListener('resize', close);
        };
    }, [place]);

    if (present.length === 0) return null;

    const toggle = () => {
        if (place) {
            setPlace(null);
            return;
        }
        const box = trigger.current?.getBoundingClientRect();
        if (!box) return;
        const up = box.bottom + 44 * present.length + 24 > window.innerHeight;
        setPlace({ top: up ? box.top - 4 : box.bottom + 4, right: window.innerWidth - box.right, up });
    };

    const run = (action: RowAction) => {
        setPlace(null);
        if (action.disabledReason) return;
        if (action.confirm) {
            setConfirming(action);
            return;
        }
        action.onSelect?.();
    };

    const safe = present.filter((action) => !action.destructive);
    const destructive = present.filter((action) => action.destructive);
    const item = (action: RowAction) => {
        const Icon = action.icon;
        const className = cx(
            'flex w-full items-center gap-2.5 px-3 py-2 text-left text-sm transition-colors',
            action.disabledReason
                ? 'cursor-not-allowed text-muted-foreground/60'
                : action.destructive
                  ? 'text-destructive hover:bg-destructive/8'
                  : 'hover:bg-accent',
        );
        const content = (
            <>
                {Icon && <Icon className="size-4 shrink-0" />}
                <span className="flex-1 truncate">{action.label}</span>
            </>
        );
        if (action.href && !action.disabledReason && !action.confirm) {
            return action.external ? (
                <a key={action.label} href={action.href} className={className} onClick={() => setPlace(null)}>
                    {content}
                </a>
            ) : (
                <Link key={action.label} href={action.href} className={className} onClick={() => setPlace(null)}>
                    {content}
                </Link>
            );
        }
        return (
            <button
                key={action.label}
                type="button"
                role="menuitem"
                title={action.disabledReason ?? undefined}
                className={className}
                onClick={() => run(action)}
            >
                {content}
            </button>
        );
    };

    return (
        <>
            {variant === 'page' ? (
                <Button
                    ref={trigger}
                    iconAfter={<ChevronDown />}
                    aria-haspopup="menu"
                    aria-expanded={!!place}
                    onClick={toggle}
                >
                    Actions
                </Button>
            ) : (
                <button
                    ref={trigger}
                    type="button"
                    aria-label={label}
                    aria-haspopup="menu"
                    aria-expanded={!!place}
                    onClick={toggle}
                    className={cx(
                        'inline-flex size-8 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground',
                        place && 'bg-accent text-foreground',
                    )}
                >
                    <Ellipsis className="size-4" />
                </button>
            )}
            {place &&
                createPortal(
                    <div
                        ref={menu}
                        role="menu"
                        style={{ top: place.top, right: place.right }}
                        className={cx(
                            'fixed z-50 min-w-48 animate-settle overflow-hidden rounded-md border bg-card py-1 shadow-lg shadow-black/10',
                            place.up && '-translate-y-full',
                        )}
                    >
                        {safe.map(item)}
                        {safe.length > 0 && destructive.length > 0 && <div className="my-1 border-t" />}
                        {destructive.map(item)}
                    </div>,
                    document.body,
                )}
            <Dialog
                open={confirming !== null}
                onClose={() => setConfirming(null)}
                title={confirming?.confirm?.title ?? ''}
            >
                {confirming && (
                    <div className="space-y-4 text-left">
                        {confirming.confirm?.description && (
                            <p className="text-sm text-muted-foreground">{confirming.confirm.description}</p>
                        )}
                        <div className="flex justify-end gap-2">
                            <Button tone="ghost" onClick={() => setConfirming(null)}>
                                Cancel
                            </Button>
                            <Button
                                tone={confirming.destructive ? 'danger' : 'primary'}
                                icon={confirming.icon ? <confirming.icon /> : undefined}
                                onClick={() => {
                                    const action = confirming;
                                    setConfirming(null);
                                    action.onSelect?.();
                                }}
                            >
                                {confirming.confirm?.confirmLabel ?? confirming.label}
                            </Button>
                        </div>
                    </div>
                )}
            </Dialog>
        </>
    );
}

export function ActionsTh() {
    return (
        <th className="sticky right-0 z-10 h-9 w-12 border-b bg-card px-2 text-right">
            <span className="sr-only">Actions</span>
        </th>
    );
}

export function ActionsTd({ children }: { children: ReactNode }) {
    return <td className="sticky right-0 z-10 h-11 w-12 border-b border-rule bg-card px-2 text-right">{children}</td>;
}
