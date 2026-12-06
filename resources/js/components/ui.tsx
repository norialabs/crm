import { Link, router, usePage } from '@inertiajs/react';
import { type Confirmation, confirmFirst, onConfirmRequest, runApproved } from '@/lib/http';
import {
    ArrowDown,
    ArrowUp,
    ArrowUpDown,
    Check,
    ChevronDown,
    ChevronsUpDown,
    Columns3,
    ChevronLeft,
    ChevronRight,
    ChevronsLeft,
    ChevronsRight,
    Ellipsis,
    Eye,
    EyeOff,
    LoaderCircle,
    Search,
    X,
} from 'lucide-react';
import {
    type ButtonHTMLAttributes,
    type ChangeEvent,
    Children,
    type CSSProperties,
    Fragment,
    isValidElement,
    useCallback,
    useLayoutEffect,
    type ComponentType,
    type InputHTMLAttributes,
    type ReactNode,
    type TextareaHTMLAttributes,
    forwardRef,
    useEffect,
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

export function CloseButton({
    onClose,
    label = 'Close',
    className,
}: {
    onClose: () => void;
    label?: string;
    className?: string;
}) {
    return (
        <button
            type="button"
            aria-label={label}
            title={label}
            onClick={onClose}
            className={cx(
                'inline-flex size-9 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground sm:size-7',
                className,
            )}
        >
            <X className="size-4" />
        </button>
    );
}

export function MenuHeader({ title, onClose }: { title: ReactNode; onClose: () => void }) {
    return (
        <div className="flex items-center justify-between gap-2 border-b py-1 pr-1 pl-3">
            <span className="min-w-0 truncate text-[11px] font-medium tracking-wide text-muted-foreground uppercase">
                {title}
            </span>
            <CloseButton onClose={onClose} />
        </div>
    );
}

export function ConfirmButton({
    onConfirm,
    children,
    icon,
    confirmLabel = 'Confirm',
    size = 'sm',
    disabled,
    title,
    description,
    'aria-label': label,
}: {
    onConfirm: () => void;
    children?: ReactNode;
    icon?: ReactNode;
    'aria-label'?: string;
    confirmLabel?: string;
    size?: 'sm' | 'md';
    disabled?: boolean;
    title?: string;
    description?: string;
}) {
    const name = typeof children === 'string' ? children : (label ?? confirmLabel);

    return (
        <Button
            size={size}
            tone="ghost"
            icon={icon}
            disabled={disabled}
            aria-label={label}
            onClick={() =>
                confirmFirst(
                    {
                        title: title ?? `${name}?`,
                        description: description ?? 'This change takes effect at once.',
                        confirmLabel,
                        destructive: true,
                    },
                    onConfirm,
                )
            }
        >
            {children}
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

export const modifierKey =
    typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform) ? 'Cmd' : 'Ctrl';

export function PasswordInput(props: Omit<InputHTMLAttributes<HTMLInputElement>, 'type'> & { placeholder: string }) {
    const [visible, setVisible] = useState(false);

    return (
        <div className="relative">
            <Input {...props} type={visible ? 'text' : 'password'} className="pr-10" />
            <button
                type="button"
                onClick={() => setVisible(!visible)}
                aria-pressed={visible}
                aria-label={visible ? 'Hide password' : 'Show password'}
                title={visible ? 'Hide password' : 'Show password'}
                className="absolute top-1/2 right-1.5 inline-flex size-8 -translate-y-1/2 items-center justify-center rounded text-muted-foreground hover:bg-accent hover:text-foreground"
            >
                {visible ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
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

interface PickOption {
    value: string;
    label: string;
    hint?: string;
    group?: string;
    disabled?: boolean;
    empty?: boolean;
}

function textOf(node: ReactNode): string {
    if (node === null || node === undefined || typeof node === 'boolean') return '';
    if (typeof node === 'string' || typeof node === 'number') return String(node);
    if (Array.isArray(node)) return node.map(textOf).join('');
    if (isValidElement<{ children?: ReactNode }>(node)) return textOf(node.props.children);
    return '';
}

function optionsOf(children: ReactNode, group?: string): PickOption[] {
    return Children.toArray(children).flatMap((child) => {
        if (
            !isValidElement<{ value?: string | number; label?: string; children?: ReactNode; disabled?: boolean }>(
                child,
            )
        )
            return [];
        if (child.type === 'optgroup') return optionsOf(child.props.children, child.props.label);
        if (child.type !== 'option') return [];
        const label = textOf(child.props.children);
        return [{ value: String(child.props.value ?? label), label, group, disabled: child.props.disabled }];
    });
}

function PickerMenu({
    anchor,
    options,
    value,
    onPick,
    onClose,
}: {
    anchor: HTMLElement;
    options: PickOption[];
    value: string | null;
    onPick: (option: PickOption) => void;
    onClose: () => void;
}) {
    const menu = useRef<HTMLDivElement>(null);
    const list = useRef<HTMLUListElement>(null);
    const search = useRef<HTMLInputElement>(null);
    const [query, setQuery] = useState('');
    const [place, setPlace] = useState<CSSProperties>({ position: 'fixed', opacity: 0 });
    const matches = useMemo(() => {
        const needle = query.trim().toLowerCase();
        if (!needle) return options;
        return options.filter(
            (option) =>
                !option.empty &&
                (option.label.toLowerCase().includes(needle) ||
                    option.hint?.toLowerCase().includes(needle) ||
                    option.group?.toLowerCase().includes(needle)),
        );
    }, [options, query]);
    const firstEnabled = (from: number, step: number) => {
        for (let index = from; index >= 0 && index < matches.length; index += step) {
            if (!matches[index]?.disabled) return index;
        }
        return -1;
    };
    const [cursor, setCursor] = useState(() => {
        const selected = options.findIndex((option) => option.value === (value ?? '') && !option.disabled);
        return selected >= 0 ? selected : 0;
    });

    useLayoutEffect(() => {
        const element = menu.current;
        if (!element) return;
        try {
            element.showPopover?.();
        } catch {
            // Already showing, or the browser has no popover support; fixed positioning still applies.
        }
        const coarse = window.matchMedia('(pointer: coarse)').matches;
        if (!coarse || options.length > 6) search.current?.focus({ preventScroll: true });
        const position = () => {
            const box = anchor.getBoundingClientRect();
            const width = Math.min(Math.max(box.width, 240), window.innerWidth - 16);
            const left = Math.min(Math.max(8, box.left), window.innerWidth - width - 8);
            const below = window.innerHeight - box.bottom;
            const upward = below < 300 && box.top > below;
            setPlace({
                position: 'fixed',
                inset: 'auto',
                margin: 0,
                left,
                width,
                maxHeight: Math.min(360, (upward ? box.top : below) - 12),
                ...(upward ? { bottom: window.innerHeight - box.top + 4 } : { top: box.bottom + 4 }),
            });
        };
        position();
        window.addEventListener('resize', position);
        window.addEventListener('scroll', position, true);
        return () => {
            window.removeEventListener('resize', position);
            window.removeEventListener('scroll', position, true);
        };
    }, [anchor]);

    useEffect(() => {
        const close = (event: MouseEvent) => {
            const target = event.target as Node;
            if (!menu.current?.contains(target) && !anchor.contains(target)) onClose();
        };
        document.addEventListener('mousedown', close);
        return () => document.removeEventListener('mousedown', close);
    }, [anchor, onClose]);

    useEffect(() => {
        list.current?.querySelector<HTMLElement>(`[data-index="${cursor}"]`)?.scrollIntoView({ block: 'nearest' });
    }, [cursor]);

    const host = anchor.closest('dialog') ?? document.body;

    return createPortal(
        <div
            ref={menu}
            popover="manual"
            style={place}
            className="flex animate-settle flex-col overflow-hidden rounded-xl border bg-card p-0 text-foreground shadow-xl ring-1 shadow-black/10 ring-black/5"
        >
            <div className="flex items-center gap-2 border-b px-3">
                <Search className="size-4 shrink-0 text-muted-foreground" />
                <input
                    ref={search}
                    value={query}
                    placeholder="Search"
                    aria-label="Search options"
                    className="h-10 w-full bg-transparent text-sm outline-none placeholder:text-muted-foreground/70"
                    onChange={(event) => {
                        setQuery(event.target.value);
                        setCursor(0);
                    }}
                    onKeyDown={(event) => {
                        if (event.key === 'ArrowDown') {
                            event.preventDefault();
                            const next = firstEnabled(cursor + 1, 1);
                            if (next >= 0) setCursor(next);
                        } else if (event.key === 'ArrowUp') {
                            event.preventDefault();
                            const next = firstEnabled(cursor - 1, -1);
                            if (next >= 0) setCursor(next);
                        } else if (event.key === 'Enter') {
                            event.preventDefault();
                            const option = matches[cursor];
                            if (option && !option.disabled) onPick(option);
                        } else if (event.key === 'Escape') {
                            event.preventDefault();
                            event.stopPropagation();
                            onClose();
                        } else if (event.key === 'Tab') {
                            onClose();
                        }
                    }}
                />
            </div>
            <ul ref={list} role="listbox" className="flex-1 overflow-y-auto p-1">
                {matches.map((option, index) => (
                    <Fragment key={`${option.group ?? ''}:${option.value}`}>
                        {option.group && option.group !== matches[index - 1]?.group && (
                            <li className="px-2.5 pt-2 pb-1 text-[11px] font-medium tracking-wide text-muted-foreground uppercase">
                                {option.group}
                            </li>
                        )}
                        <li
                            role="option"
                            aria-selected={option.value === (value ?? '')}
                            aria-disabled={option.disabled}
                        >
                            <button
                                type="button"
                                data-index={index}
                                disabled={option.disabled}
                                onMouseEnter={() => !option.disabled && setCursor(index)}
                                onClick={() => onPick(option)}
                                className={cx(
                                    'flex w-full items-center gap-2 rounded-md px-2.5 py-2 text-left text-sm disabled:opacity-45',
                                    index === cursor && 'bg-accent',
                                    option.empty && 'text-muted-foreground',
                                )}
                            >
                                <span className="min-w-0 flex-1 truncate">
                                    {option.label}
                                    {option.hint && (
                                        <span className="ml-2 text-xs text-muted-foreground">{option.hint}</span>
                                    )}
                                </span>
                                {option.value === (value ?? '') && <Check className="size-4 shrink-0 text-primary" />}
                            </button>
                        </li>
                    </Fragment>
                ))}
                {matches.length === 0 && <li className="px-2.5 py-3 text-sm text-muted-foreground">No matches</li>}
            </ul>
        </div>,
        host,
    );
}

export function Select({
    value,
    onChange,
    children,
    className,
    dense,
    disabled,
    id,
    placeholder = 'Choose',
    'aria-label': ariaLabel,
}: {
    value?: string | number | null;
    onChange?: (event: ChangeEvent<HTMLSelectElement>) => void;
    children: ReactNode;
    className?: string;
    dense?: boolean;
    disabled?: boolean;
    id?: string;
    placeholder?: string;
    'aria-label'?: string;
}) {
    const trigger = useRef<HTMLButtonElement>(null);
    const [open, setOpen] = useState(false);
    const options = useMemo(() => optionsOf(children), [children]);
    const current = value === null || value === undefined ? '' : String(value);
    const selected = options.find((option) => option.value === current);
    const close = useCallback(() => {
        setOpen(false);
        trigger.current?.focus();
    }, []);

    return (
        <>
            <button
                ref={trigger}
                id={id}
                type="button"
                disabled={disabled}
                aria-label={ariaLabel}
                aria-haspopup="listbox"
                aria-expanded={open}
                onClick={(event) => {
                    event.preventDefault();
                    setOpen(!open);
                }}
                onKeyDown={(event) => {
                    if (!open && (event.key === 'ArrowDown' || event.key === 'ArrowUp')) {
                        event.preventDefault();
                        setOpen(true);
                    }
                }}
                className={cx(
                    control,
                    'flex items-center justify-between gap-2 text-left',
                    dense ? 'h-8' : 'h-11 sm:h-10',
                    open && 'border-ring ring-3 ring-ring/15',
                    className,
                )}
            >
                <span className={cx('min-w-0 truncate', !selected && 'text-muted-foreground')}>
                    {selected?.label ?? placeholder}
                </span>
                <ChevronsUpDown className="size-3.5 shrink-0 text-muted-foreground" />
            </button>
            {open && trigger.current && (
                <PickerMenu
                    anchor={trigger.current}
                    options={options}
                    value={current}
                    onClose={close}
                    onPick={(option) => {
                        close();
                        if (option.value !== current)
                            onChange?.({
                                target: { value: option.value },
                                currentTarget: { value: option.value },
                            } as ChangeEvent<HTMLSelectElement>);
                    }}
                />
            )}
        </>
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
    const trigger = useRef<HTMLButtonElement>(null);
    const [open, setOpen] = useState(false);
    const selected = choices.find((choice) => choice.id === value) ?? null;
    const options = useMemo<PickOption[]>(
        () => [
            ...(allowEmpty ? [{ value: '', label: placeholder, empty: true }] : []),
            ...choices.map((choice) => ({ value: choice.id, label: choice.label, hint: choice.hint ?? undefined })),
        ],
        [choices, allowEmpty, placeholder],
    );
    const close = useCallback(() => {
        setOpen(false);
        trigger.current?.focus();
    }, []);

    return (
        <>
            <button
                ref={trigger}
                type="button"
                aria-haspopup="listbox"
                aria-expanded={open}
                onClick={(event) => {
                    event.preventDefault();
                    setOpen(!open);
                }}
                className={cx(
                    control,
                    'flex h-11 items-center justify-between gap-2 text-left sm:h-10',
                    open && 'border-ring ring-3 ring-ring/15',
                    invalid && 'border-destructive',
                )}
            >
                <span className={cx('min-w-0 truncate', !selected && 'text-muted-foreground')}>
                    {selected ? selected.label : placeholder}
                </span>
                <ChevronsUpDown className="size-3.5 shrink-0 text-muted-foreground" />
            </button>
            {open && trigger.current && (
                <PickerMenu
                    anchor={trigger.current}
                    options={options}
                    value={value ?? ''}
                    onClose={close}
                    onPick={(option) => {
                        close();
                        onChange(option.value || null);
                    }}
                />
            )}
        </>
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
        <section className={cx('min-w-0 rounded-lg border bg-card', className)}>
            {(title || actions) && (
                <header className="flex min-h-11 flex-wrap items-center justify-between gap-x-3 gap-y-1.5 border-b px-4 py-2">
                    <div className="flex min-w-0 items-baseline gap-2">
                        <h2 className="shrink-0 text-sm font-semibold">{title}</h2>
                        {note && <span className="min-w-0 truncate text-xs text-muted-foreground">{note}</span>}
                    </div>
                    {actions && <div className="flex max-w-full flex-wrap items-center gap-1.5">{actions}</div>}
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
        <div className="flex min-w-0 flex-col gap-1 bg-card px-3 py-3 sm:px-4">
            <span className="eyebrow truncate">{label}</span>
            <span
                className={cx(
                    'figure animate-settle truncate text-lg font-medium sm:text-xl',
                    tone === 'success' && 'text-success',
                    tone === 'warning' && 'text-warning',
                    tone === 'destructive' && 'text-destructive',
                )}
            >
                {value}
            </span>
            {detail && <span className="line-clamp-2 text-xs text-muted-foreground">{detail}</span>}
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

    return (
        <div
            className={cx(
                'grid grid-cols-2 gap-px overflow-hidden rounded-lg border bg-border max-sm:[&>*:last-child:nth-child(odd)]:col-span-2',
                grid,
            )}
        >
            {children}
        </div>
    );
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

const avatarTones = [
    'bg-blue-500/15 text-blue-700 dark:text-blue-300',
    'bg-cyan-500/15 text-cyan-700 dark:text-cyan-300',
    'bg-emerald-500/15 text-emerald-700 dark:text-emerald-300',
    'bg-amber-500/18 text-amber-800 dark:text-amber-300',
    'bg-orange-500/15 text-orange-700 dark:text-orange-300',
    'bg-rose-500/15 text-rose-700 dark:text-rose-300',
    'bg-violet-500/15 text-violet-700 dark:text-violet-300',
    'bg-indigo-500/15 text-indigo-700 dark:text-indigo-300',
    'bg-teal-500/15 text-teal-700 dark:text-teal-300',
    'bg-fuchsia-500/15 text-fuchsia-700 dark:text-fuchsia-300',
];

const avatarSizes = {
    xs: 'size-5 text-[9px]',
    sm: 'size-6 text-[10px]',
    md: 'size-8 text-xs',
    lg: 'size-10 text-sm',
    xl: 'size-16 text-xl',
};

function toneOf(seed: string): string {
    let hash = 0;
    for (const character of seed) hash = (hash * 31 + character.charCodeAt(0)) >>> 0;
    return avatarTones[hash % avatarTones.length] ?? avatarTones[0]!;
}

export function avatarUrl(user: { id: string; avatar?: string | null } | null | undefined): string | null {
    return user?.avatar ? `/avatars/${user.id}?v=${encodeURIComponent(user.avatar.split('/').pop() ?? '')}` : null;
}

export function Avatar({
    name,
    user,
    size = 'md',
    ring,
}: {
    name?: string;
    user?: { id: string; name: string; avatar?: string | null } | null;
    size?: keyof typeof avatarSizes;
    ring?: boolean;
}) {
    const label = user?.name ?? name ?? '';
    const src = avatarUrl(user);
    const [broken, setBroken] = useState<string | null>(null);

    return (
        <span
            title={label}
            className={cx(
                'relative inline-flex shrink-0 items-center justify-center overflow-hidden rounded-full font-semibold tracking-tight select-none',
                avatarSizes[size],
                toneOf(user?.id ?? label),
                ring && 'ring-2 ring-card',
            )}
        >
            {src && broken !== src ? (
                <img
                    src={src}
                    alt=""
                    loading="lazy"
                    onError={() => setBroken(src)}
                    className="absolute inset-0 size-full object-cover"
                />
            ) : (
                initials(label)
            )}
        </span>
    );
}

const listKeys = new Set(['page', 'sort', 'dir', 'per_page', 'view', 'week', 'whose', 'pipeline', 'show']);

export function PageHeader({
    title,
    eyebrow,
    actions,
    controls,
    children,
    collapsible,
}: {
    title: ReactNode;
    eyebrow?: ReactNode;
    actions?: ReactNode;
    controls?: ReactNode;
    children?: ReactNode;
    collapsible?: boolean;
}) {
    const { params } = useListQuery();
    const [open, setOpen] = useState(false);
    const active = [...params.entries()].filter(
        ([key, value]) => value && !listKeys.has(key) && key !== 'value',
    ).length;

    return (
        <header className="flex flex-col gap-3 border-b bg-card/60 px-4 py-3 sm:px-6 sm:py-4">
            <div className="flex flex-wrap items-end justify-between gap-x-3 gap-y-2.5">
                <div className="flex max-w-full min-w-0 flex-col gap-1">
                    {eyebrow && <span className="eyebrow">{eyebrow}</span>}
                    <h1 className="truncate font-display text-xl font-semibold sm:text-2xl">{title}</h1>
                </div>
                {actions && (
                    <div className="flex max-w-full flex-wrap items-center gap-2 sm:justify-end">{actions}</div>
                )}
            </div>
            {controls && <div className="flex flex-wrap items-center gap-2">{controls}</div>}
            {collapsible && children && (
                <button
                    type="button"
                    aria-expanded={open}
                    onClick={() => setOpen(!open)}
                    className="flex h-10 items-center gap-2 rounded-md border bg-card px-3 text-sm text-muted-foreground sm:hidden"
                >
                    <Search className="size-4" />
                    <span className="flex-1 text-left">{open ? 'Hide search and filter' : 'Search and filter'}</span>
                    {active > 0 && (
                        <span className="figure rounded-full bg-primary px-1.5 text-[11px] leading-5 font-semibold text-primary-foreground">
                            {active}
                        </span>
                    )}
                    {open ? <X className="size-4" /> : <ChevronDown className="size-4" />}
                </button>
            )}
            {children && (
                <div
                    className={cx(
                        collapsible && !open && 'max-sm:hidden',
                        collapsible && 'max-sm:[&>div]:grid max-sm:[&>div]:grid-cols-1 max-sm:[&>div>*]:w-full',
                    )}
                >
                    {children}
                </div>
            )}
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
    confirmation,
    centered,
    hideHeader,
    wide,
}: {
    open: boolean;
    onClose: () => void;
    title: string;
    children: ReactNode;
    confirmation?: boolean;
    centered?: boolean;
    hideHeader?: boolean;
    wide?: boolean;
}) {
    const ref = useRef<HTMLDialogElement>(null);
    const side = !confirmation && !centered;

    useEffect(() => {
        const dialog = ref.current;
        if (!dialog) return;
        if (open && !dialog.open) {
            dialog.showModal();
            const first =
                dialog.querySelector<HTMLElement>(
                    'input:not([type=hidden]):not([type=checkbox]):not([type=radio]):not([disabled]), textarea:not([disabled])',
                ) ??
                dialog.querySelector<HTMLElement>(
                    'button:not([disabled]):not([aria-label="Close"]), select:not([disabled]), [tabindex]:not([tabindex="-1"])',
                );
            first?.focus();
        }
        if (!open && dialog.open) dialog.close();
    }, [open]);

    return (
        <dialog
            ref={ref}
            aria-label={hideHeader ? title : undefined}
            onClose={onClose}
            onClick={(event) => {
                if (event.target === ref.current) onClose();
            }}
            className={cx(
                'm-0 max-h-dvh bg-card p-0 text-foreground shadow-2xl backdrop:bg-black/25',
                side
                    ? cx('ml-auto h-dvh w-full animate-slide-in border-l', wide ? 'max-w-3xl' : 'max-w-xl')
                    : centered
                      ? 'mx-auto mt-[10vh] w-[calc(100%-2rem)] max-w-xl animate-settle overflow-hidden rounded-lg border'
                      : 'mx-auto mt-[8vh] w-[calc(100%-2rem)] max-w-lg animate-settle rounded-lg border',
            )}
        >
            {open && (
                <div className={cx('flex flex-col', side && 'h-full')}>
                    {!hideHeader && (
                        <header className="flex h-12 shrink-0 items-center justify-between border-b px-4">
                            <h2 className="text-sm font-semibold">{title}</h2>
                            <Button size="sm" tone="ghost" onClick={onClose} aria-label="Close">
                                <X className="size-4" />
                            </Button>
                        </header>
                    )}
                    <div className={cx(hideHeader ? '' : 'p-4', side && 'flex-1 overflow-y-auto')}>{children}</div>
                </div>
            )}
        </dialog>
    );
}

type QueryValue = string | number | boolean | null | undefined;

export function useListQuery() {
    const { url } = usePage();
    const [path = '', search = ''] = url.split('?');
    const params = new URLSearchParams(search);

    const visit = (changes: Record<string, QueryValue>, options: { replace?: boolean } = {}) => {
        const next = new URLSearchParams(params);
        for (const [key, value] of Object.entries(changes)) {
            if (value === null || value === undefined || value === '' || value === false) next.delete(key);
            else next.set(key, String(value));
        }
        if (!('page' in changes)) next.delete('page');
        const query = next.toString();
        router.get(
            query ? `${path}?${query}` : path,
            {},
            { preserveState: true, preserveScroll: true, replace: options.replace },
        );
    };

    return { params, visit };
}

export function SortTh({
    column,
    children,
    align = 'left',
    first = 'asc',
}: {
    column: string;
    children: ReactNode;
    align?: 'left' | 'right';
    first?: 'asc' | 'desc';
}) {
    const { params, visit } = useListQuery();
    const active = params.get('sort') === column;
    const dir = active ? (params.get('dir') === 'desc' ? 'desc' : 'asc') : null;
    const Icon = dir === 'asc' ? ArrowUp : dir === 'desc' ? ArrowDown : ArrowUpDown;
    const next = dir === null ? first : dir === first ? (first === 'asc' ? 'desc' : 'asc') : null;

    return (
        <th
            aria-sort={dir === 'asc' ? 'ascending' : dir === 'desc' ? 'descending' : 'none'}
            className={cx('h-9 border-b px-4 whitespace-nowrap', align === 'right' ? 'text-right' : 'text-left')}
        >
            <button
                type="button"
                onClick={() => visit({ sort: next ? column : null, dir: next })}
                className={cx(
                    'group inline-flex items-center gap-1 text-[11px] font-medium tracking-wide uppercase transition-colors',
                    active ? 'text-foreground' : 'text-muted-foreground hover:text-foreground',
                    align === 'right' && 'flex-row-reverse',
                )}
            >
                {children}
                <Icon className={cx('size-3', !active && 'opacity-0 group-hover:opacity-60')} />
            </button>
        </th>
    );
}

export function SearchInput({ placeholder, className = 'w-64' }: { placeholder: string; className?: string }) {
    const { params, visit } = useListQuery();
    const current = params.get('q') ?? '';
    const [value, setValue] = useState(current);
    const [seen, setSeen] = useState(current);
    const sent = useRef(current);
    const input = useRef<HTMLInputElement>(null);

    if (seen !== current) {
        setSeen(current);
        if (current !== sent.current) setValue(current);
        sent.current = current;
    }

    useEffect(() => {
        if (value.trim() === current) return;
        const timer = setTimeout(() => {
            sent.current = value.trim();
            visit({ q: value.trim() || null }, { replace: true });
        }, 300);
        return () => clearTimeout(timer);
    });

    useEffect(() => {
        const focus = (event: KeyboardEvent) => {
            const target = event.target as HTMLElement;
            if (event.key !== '/' || target.closest('input, textarea, select, [contenteditable="true"]')) return;
            event.preventDefault();
            input.current?.focus();
        };
        window.addEventListener('keydown', focus);
        return () => window.removeEventListener('keydown', focus);
    }, []);

    return (
        <div className={cx('relative', className)}>
            <Search className="pointer-events-none absolute top-1/2 left-3 size-4 -translate-y-1/2 text-muted-foreground" />
            <Input
                ref={input}
                type="search"
                className="pr-14 pl-9 [&::-webkit-search-cancel-button]:hidden"
                placeholder={placeholder}
                value={value}
                onChange={(event) => setValue(event.target.value)}
                onKeyDown={(event) => {
                    if (event.key === 'Escape' && value) {
                        event.preventDefault();
                        setValue('');
                    }
                }}
            />
            {value ? (
                <button
                    type="button"
                    aria-label="Clear search"
                    onClick={() => {
                        setValue('');
                        input.current?.focus();
                    }}
                    className="absolute top-1/2 right-2 inline-flex size-7 -translate-y-1/2 items-center justify-center rounded text-muted-foreground hover:bg-accent hover:text-foreground"
                >
                    <X className="size-3.5" />
                </button>
            ) : (
                <kbd className="pointer-events-none absolute top-1/2 right-2.5 hidden -translate-y-1/2 rounded border px-1.5 font-mono text-[10px] text-muted-foreground sm:block">
                    /
                </kbd>
            )}
        </div>
    );
}

export function ClearFilters({ keys }: { keys: string[] }) {
    const { params, visit } = useListQuery();
    const active = keys.filter((key) => key !== 'value' && params.get(key));
    if (active.length === 0) return null;

    return (
        <Button
            tone="ghost"
            icon={<X />}
            onClick={() => visit(Object.fromEntries(keys.map((key) => [key, null])), { replace: true })}
        >
            Clear {active.length > 1 ? `${active.length} filters` : 'filter'}
        </Button>
    );
}

export interface ColumnChoice {
    key: string;
    label: string;
}

export function useColumns(list: string, columns: ColumnChoice[]) {
    const storageKey = `noria:columns:${list}`;
    const [hidden, setHidden] = useState<string[]>(() => {
        try {
            return JSON.parse(window.localStorage.getItem(storageKey) ?? '[]') as string[];
        } catch {
            return [];
        }
    });
    const toggle = (key: string) => {
        const next = hidden.includes(key) ? hidden.filter((entry) => entry !== key) : [...hidden, key];
        setHidden(next);
        window.localStorage.setItem(storageKey, JSON.stringify(next));
    };

    return { columns, shows: (key: string) => !hidden.includes(key), toggle };
}

export function ColumnsMenu({ picker }: { picker: ReturnType<typeof useColumns> }) {
    const [open, setOpen] = useState(false);
    const box = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (!open) return;
        const close = (event: MouseEvent | KeyboardEvent) => {
            if (event instanceof KeyboardEvent ? event.key === 'Escape' : !box.current?.contains(event.target as Node))
                setOpen(false);
        };
        window.addEventListener('mousedown', close);
        window.addEventListener('keydown', close);
        return () => {
            window.removeEventListener('mousedown', close);
            window.removeEventListener('keydown', close);
        };
    }, [open]);

    return (
        <div ref={box} className="relative">
            <Button tone="ghost" icon={<Columns3 />} aria-expanded={open} onClick={() => setOpen(!open)}>
                Columns
            </Button>
            {open && (
                <div className="absolute top-full right-0 z-40 mt-1 w-52 animate-settle rounded-md border bg-card shadow-lg shadow-black/10">
                    <MenuHeader title="Columns" onClose={() => setOpen(false)} />
                    <div className="p-1">
                        {picker.columns.map((column) => (
                            <label
                                key={column.key}
                                className="flex cursor-pointer items-center gap-2 rounded px-2 py-1.5 text-sm hover:bg-accent"
                            >
                                <input
                                    type="checkbox"
                                    checked={picker.shows(column.key)}
                                    onChange={() => picker.toggle(column.key)}
                                />
                                {column.label}
                            </label>
                        ))}
                    </div>
                </div>
            )}
        </div>
    );
}

export function InlineSelect({
    label,
    value,
    choices,
    onChange,
    children,
}: {
    label: string;
    value: string | null;
    choices: Array<{ id: string; label: string }>;
    onChange: (value: string) => void;
    children: ReactNode;
}) {
    const trigger = useRef<HTMLButtonElement>(null);
    const [open, setOpen] = useState(false);
    const options = useMemo(() => choices.map((choice) => ({ value: choice.id, label: choice.label })), [choices]);
    const close = useCallback(() => setOpen(false), []);

    return (
        <>
            <button
                ref={trigger}
                type="button"
                aria-label={label}
                aria-haspopup="listbox"
                aria-expanded={open}
                onClick={() => setOpen(!open)}
                className={cx(
                    'group/inline -mx-1 inline-flex items-center gap-1 rounded px-1 whitespace-nowrap hover:bg-accent',
                    open && 'bg-accent',
                )}
            >
                <span>{children}</span>
                <ChevronDown className="size-3 shrink-0 text-muted-foreground opacity-45 transition-opacity group-hover/inline:opacity-100 [@media(hover:none)]:opacity-65" />
            </button>
            {open && trigger.current && (
                <PickerMenu
                    anchor={trigger.current}
                    options={options}
                    value={value}
                    onClose={close}
                    onPick={(option) => {
                        close();
                        if (option.value !== value) onChange(option.value);
                    }}
                />
            )}
        </>
    );
}

export function InlineEdit({
    label,
    value,
    type = 'text',
    numeric = false,
    placeholder,
    onSave,
    children,
}: {
    label: string;
    value: string;
    type?: 'text' | 'date';
    numeric?: boolean;
    placeholder: string;
    onSave: (value: string) => void;
    children: ReactNode;
}) {
    const [editing, setEditing] = useState(false);
    const [draft, setDraft] = useState(value);
    const finish = (save: boolean) => {
        setEditing(false);
        if (save && draft.trim() !== value) onSave(draft.trim());
    };

    if (!editing)
        return (
            <button
                type="button"
                aria-label={label}
                className="-mx-1 inline-flex items-center gap-1 rounded px-1 whitespace-nowrap underline decoration-border decoration-dashed underline-offset-4 hover:bg-accent hover:decoration-foreground/40"
                onClick={() => {
                    setDraft(value);
                    setEditing(true);
                }}
            >
                {children}
            </button>
        );

    return (
        <input
            autoFocus
            aria-label={label}
            type={type}
            placeholder={placeholder}
            value={draft}
            inputMode={numeric ? 'decimal' : undefined}
            className={cx(control, 'h-7 w-32 px-1.5 text-xs', numeric && 'figure text-right')}
            onChange={(event) => setDraft(event.target.value)}
            onBlur={() => finish(true)}
            onKeyDown={(event) => {
                if (event.key === 'Enter') finish(true);
                if (event.key === 'Escape') finish(false);
            }}
        />
    );
}

export const pageSizes = [10, 25, 50, 100];

export function Pagination<T>({ page }: { page: Paginated<T> }) {
    const { params, visit } = useListQuery();
    if (page.total === 0) return null;

    const size = Number(params.get('per_page')) || 25;
    const current = page.current_page;
    const last = page.last_page;
    const go = (number: number) => visit({ page: number > 1 ? number : null });
    const numbers = Array.from(new Set([1, current - 1, current, current + 1, last]))
        .filter((number) => number >= 1 && number <= last)
        .sort((a, b) => a - b);
    const step = (label: string, Icon: typeof ChevronLeft, target: number, disabled: boolean) => (
        <button
            type="button"
            aria-label={label}
            title={label}
            disabled={disabled}
            onClick={() => go(target)}
            className="inline-flex size-9 items-center justify-center rounded-md border bg-card text-muted-foreground transition-colors hover:bg-accent hover:text-foreground disabled:pointer-events-none disabled:opacity-40 sm:size-8"
        >
            <Icon className="size-4" />
        </button>
    );

    return (
        <nav className="flex flex-wrap items-center justify-between gap-3 border-t px-4 py-2.5 text-xs text-muted-foreground">
            <div className="flex items-center gap-3">
                <span className="figure">
                    {page.from}-{page.to} of {page.total}
                </span>
                <div className="flex items-center gap-1.5">
                    Rows
                    <Select
                        dense
                        aria-label="Rows per page"
                        value={size}
                        onChange={(event) =>
                            visit({ per_page: Number(event.target.value) === 25 ? null : event.target.value })
                        }
                        className="figure w-20 text-xs"
                    >
                        {pageSizes.map((option) => (
                            <option key={option} value={option}>
                                {option}
                            </option>
                        ))}
                    </Select>
                </div>
            </div>
            {last > 1 && (
                <div className="flex items-center gap-1">
                    {step('First page', ChevronsLeft, 1, current === 1)}
                    {step('Previous page', ChevronLeft, current - 1, current === 1)}
                    {numbers.map((number, index) => (
                        <span key={number} className="flex items-center gap-1">
                            {index > 0 && number - (numbers[index - 1] ?? number) > 1 && (
                                <span className="px-1">...</span>
                            )}
                            <button
                                type="button"
                                aria-current={number === current ? 'page' : undefined}
                                onClick={() => go(number)}
                                className={cx(
                                    'figure inline-flex h-9 min-w-9 items-center justify-center rounded-md border px-2 transition-colors sm:h-8 sm:min-w-8',
                                    number === current
                                        ? 'border-primary bg-primary text-primary-foreground'
                                        : 'bg-card text-foreground hover:bg-accent',
                                )}
                            >
                                {number}
                            </button>
                        </span>
                    ))}
                    {step('Next page', ChevronRight, current + 1, current === last)}
                    {step('Last page', ChevronsRight, last, current === last)}
                </div>
            )}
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

export function Table({
    children,
    nowrap,
    scroll,
    stack = Boolean(scroll),
}: {
    children: ReactNode;
    nowrap?: boolean;
    scroll?: boolean;
    stack?: boolean;
}) {
    return (
        <div
            className={cx(
                'overflow-x-auto',
                stack && 'table-stack',
                scroll && 'max-h-[calc(100dvh-18rem)] overflow-y-auto',
            )}
        >
            <table
                className={cx(
                    'w-full text-sm',
                    nowrap && '[&_td]:whitespace-nowrap [&_th]:whitespace-nowrap',
                    scroll && '[&_thead_th]:sticky [&_thead_th]:top-0 [&_thead_th]:z-20 [&_thead_th]:bg-card',
                )}
            >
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
    lead,
    empty,
    label,
}: {
    children?: ReactNode;
    align?: 'left' | 'right';
    className?: string;
    lead?: boolean;
    empty?: boolean;
    label?: string;
}) {
    return (
        <td
            data-lead={lead || undefined}
            data-empty={empty || undefined}
            data-label={label || undefined}
            className={cx('h-11 border-b border-rule px-4', align === 'right' && 'text-right', className)}
        >
            {children}
        </td>
    );
}

export function StatusBadge({ status }: { status: DealStatus }) {
    const tone = status === 'won' ? 'success' : status === 'lost' ? 'destructive' : 'primary';
    return <Badge tone={tone}>{status}</Badge>;
}

export function ConfirmHost() {
    const [request, setRequest] = useState<(Confirmation & { run: () => void }) | null>(null);

    useEffect(() => onConfirmRequest(setRequest), []);

    return (
        <Dialog confirmation open={request !== null} onClose={() => setRequest(null)} title={request?.title ?? ''}>
            {request && (
                <form
                    className="space-y-4 text-left"
                    onSubmit={(event) => {
                        event.preventDefault();
                        const confirmed = request;
                        setRequest(null);
                        runApproved(confirmed.run);
                    }}
                >
                    {request.description && <p className="text-sm text-muted-foreground">{request.description}</p>}
                    <div className="flex justify-end gap-2">
                        <Button tone="ghost" onClick={() => setRequest(null)}>
                            Cancel
                        </Button>
                        <Button type="submit" tone={request.destructive ? 'danger' : 'primary'} autoFocus>
                            {request.confirmLabel ?? 'Confirm'}
                        </Button>
                    </div>
                </form>
            )}
        </Dialog>
    );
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
        const up = box.bottom + 44 * present.length + 64 > window.innerHeight;
        setPlace({ top: up ? box.top - 4 : box.bottom + 4, right: window.innerWidth - box.right, up });
    };

    const run = (action: RowAction) => {
        setPlace(null);
        if (action.disabledReason) return;
        if (action.confirm) {
            const { title, description, confirmLabel } = action.confirm;
            confirmFirst(
                { title, description, confirmLabel: confirmLabel ?? action.label, destructive: action.destructive },
                () => action.onSelect?.(),
            );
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
                <a
                    key={action.label}
                    href={action.href}
                    target={action.href.startsWith('http') ? '_blank' : undefined}
                    rel={action.href.startsWith('http') ? 'noreferrer' : undefined}
                    className={className}
                    onClick={() => setPlace(null)}
                >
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
                        'inline-flex size-10 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-accent hover:text-foreground sm:size-8',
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
                            'fixed z-50 max-w-72 min-w-52 animate-settle overflow-hidden rounded-md border bg-card pb-1 shadow-lg shadow-black/10',
                            place.up && '-translate-y-full',
                        )}
                    >
                        <MenuHeader title={label.replace(/^Actions for /, '')} onClose={() => setPlace(null)} />
                        <div className="h-1" />
                        {safe.map(item)}
                        {safe.length > 0 && destructive.length > 0 && <div className="my-1 border-t" />}
                        {destructive.map(item)}
                    </div>,
                    document.body,
                )}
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
    return (
        <td data-actions className="sticky right-0 z-10 h-11 w-12 border-b border-rule bg-card px-2 text-right">
            {children}
        </td>
    );
}
