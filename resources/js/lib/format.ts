import type { Currency, FieldKind } from '@/types';

let currencies: Record<string, Currency> = {};

export function registerCurrencies(table: Record<string, Currency>): void {
    currencies = table;
}

export function currencyCodes(): string[] {
    return Object.keys(currencies).sort();
}

export function exponent(currency: string): number {
    return currencies[currency]?.exponent ?? 0;
}

export function currencySymbol(currency: string): string {
    return currencies[currency]?.symbol ?? currency;
}

export function money(minor: number, currency: string, options: { compact?: boolean } = {}): string {
    const major = minor / 10 ** exponent(currency);
    const amount =
        options.compact && Math.abs(major) >= 10_000
            ? new Intl.NumberFormat('en', { notation: 'compact', maximumFractionDigits: 1 }).format(Math.abs(major))
            : new Intl.NumberFormat('en', {
                  minimumFractionDigits: 0,
                  maximumFractionDigits: exponent(currency),
              }).format(Math.abs(major));
    const symbol = currencySymbol(currency);
    const gap = /[A-Za-z]$/.test(symbol) ? ' ' : '';

    return `${major < 0 ? '-' : ''}${symbol}${gap}${amount}`;
}

export function toMajor(minor: number, currency: string): string {
    const digits = exponent(currency);
    return (minor / 10 ** digits).toFixed(digits);
}

export function percent(bps: number): string {
    return `${(bps / 100).toLocaleString('en', { maximumFractionDigits: 2 })}%`;
}

export function count(value: number): string {
    return new Intl.NumberFormat('en').format(value);
}

export function date(value: string | null, timeZone?: string): string {
    if (!value) return '-';

    const isCalendarDate = value.length === 10;
    const parsed = isCalendarDate ? new Date(`${value}T00:00:00Z`) : new Date(value);

    return new Intl.DateTimeFormat('en-GB', {
        day: 'numeric',
        month: 'short',
        year: parsed.getUTCFullYear() === new Date().getUTCFullYear() ? undefined : 'numeric',
        timeZone: isCalendarDate ? 'UTC' : timeZone,
    }).format(parsed);
}

export function dateTime(value: string | null, timeZone?: string): string {
    if (!value) return '-';

    return new Intl.DateTimeFormat('en-GB', {
        day: 'numeric',
        month: 'short',
        hour: '2-digit',
        minute: '2-digit',
        timeZone,
    }).format(new Date(value));
}

export function ago(value: string | null): string {
    if (!value) return '-';

    const seconds = (Date.now() - new Date(value).getTime()) / 1000;
    const future = seconds < 0;
    const span = Math.abs(seconds);

    const [amount, unit] =
        span < 60
            ? [0, 'now']
            : span < 3600
              ? [Math.round(span / 60), 'm']
              : span < 86_400
                ? [Math.round(span / 3600), 'h']
                : span < 86_400 * 60
                  ? [Math.round(span / 86_400), 'd']
                  : [Math.round(span / (86_400 * 30)), 'mo'];

    if (unit === 'now') return 'just now';

    return future ? `in ${amount}${unit}` : `${amount}${unit} ago`;
}

export function daysSince(value: string): number {
    return Math.floor((Date.now() - new Date(value).getTime()) / 86_400_000);
}

export function localInput(value: string | null, timeZone: string): string {
    if (!value) return '';

    const parts = new Intl.DateTimeFormat('en-CA', {
        timeZone,
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        hourCycle: 'h23',
    }).formatToParts(new Date(value));

    const part = (type: string) => parts.find((entry) => entry.type === type)?.value ?? '';

    return `${part('year')}-${part('month')}-${part('day')}T${part('hour')}:${part('minute')}`;
}

export function fullName(contact: { first_name: string; last_name: string | null }): string {
    return contact.last_name ? `${contact.first_name} ${contact.last_name}` : contact.first_name;
}

export function initials(name: string): string {
    return name
        .split(/\s+/)
        .filter(Boolean)
        .slice(0, 2)
        .map((part) => part[0]?.toUpperCase())
        .join('');
}

export function lineTotal(line: { unit_price_minor: number; quantity: number; discount_bps: number }): number {
    return Math.trunc((line.unit_price_minor * line.quantity * (10_000 - line.discount_bps)) / 10_000);
}

export function plural(amount: number, noun: string): string {
    return `${count(amount)} ${noun}${amount === 1 ? '' : 's'}`;
}

export const fieldKindLabels: Record<FieldKind, string> = {
    text: 'Short text',
    long_text: 'Long text',
    number: 'Number',
    money: 'Amount',
    date: 'Date',
    boolean: 'Yes or no',
    choice: 'One choice',
    multi_choice: 'Several choices',
    url: 'Web address',
    email: 'Email',
    phone: 'Phone',
};
