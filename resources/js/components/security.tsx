import { router, useForm, usePage } from '@inertiajs/react';
import {
    CalendarCheck,
    Copy,
    Fingerprint,
    Laptop,
    Link2,
    LogOut,
    RefreshCw,
    ShieldCheck,
    ShieldOff,
    Trash2,
    Unlink,
} from 'lucide-react';
import { useMemo, useState } from 'react';
import { renderSVG } from 'uqr';
import { Badge, Button, ConfirmButton, Empty, Field, FieldAction, Input, Panel, RowActions } from '@/components/ui';
import { ago } from '@/lib/format';
import { createPasskey, passkeysSupported } from '@/lib/passkeys';
import { RequestError } from '@/lib/http';
import type { MailboxConnection } from '@/types';

export interface Security {
    two_factor: boolean;
    pending_secret: string | null;
    pending_uri: string | null;
    recovery_left: number;
    passkeys: Array<{ id: string; name: string; last_used_at: string | null; created_at: string }>;
    sessions: Array<{
        id: string;
        ip_address: string | null;
        user_agent: string | null;
        last_activity: string;
        current: boolean;
    }>;
}

export function TwoFactorPanel({ security, path }: { security: Security; path: string }) {
    const { flash } = usePage();
    const codes = (flash as Record<string, unknown> | undefined)?.recovery_codes;
    const confirm = useForm({ code: '' });
    const disable = useForm({ code: '' });
    const qr = useMemo(
        () => (security.pending_uri ? renderSVG(security.pending_uri, { border: 1 }) : null),
        [security.pending_uri],
    );

    return (
        <Panel
            title="Two-factor sign-in"
            note={security.two_factor ? `${security.recovery_left} recovery codes left` : undefined}
            actions={security.two_factor ? <Badge tone="success">On</Badge> : <Badge>Off</Badge>}
        >
            {Array.isArray(codes) && (
                <div className="mb-4 rounded-md border border-warning/40 bg-warning/10 p-3">
                    <p className="text-sm font-medium">
                        Save these recovery codes now. Each works once, and you won't see them again.
                    </p>
                    <ul className="figure mt-2 grid grid-cols-2 gap-1 text-sm sm:grid-cols-5">
                        {codes.map((code) => (
                            <li key={String(code)}>{String(code)}</li>
                        ))}
                    </ul>
                    <Button
                        size="sm"
                        className="mt-2"
                        icon={<Copy />}
                        onClick={() => navigator.clipboard?.writeText(codes.join('\n'))}
                    >
                        Copy
                    </Button>
                </div>
            )}

            {!security.two_factor && !security.pending_secret && (
                <div className="flex flex-wrap items-center justify-between gap-3">
                    <p className="text-sm text-muted-foreground">
                        Ask for a code from an authenticator app, such as Google Authenticator or 1Password, after your
                        password.
                    </p>
                    <Button
                        icon={<ShieldCheck />}
                        onClick={() => router.post(`${path}/two-factor`, {}, { preserveScroll: true })}
                    >
                        Set up
                    </Button>
                </div>
            )}

            {!security.two_factor && security.pending_secret && (
                <div className="grid gap-4 sm:grid-cols-[10rem_1fr]">
                    {qr && (
                        <div
                            className="rounded-md border bg-white p-1 [&_svg]:h-auto [&_svg]:w-full"
                            aria-label="QR code for your authenticator app"
                            dangerouslySetInnerHTML={{ __html: qr }}
                        />
                    )}
                    <form
                        className="space-y-3"
                        onSubmit={(event) => {
                            event.preventDefault();
                            confirm.put(`${path}/two-factor`, {
                                preserveScroll: true,
                                onSuccess: () => confirm.reset(),
                            });
                        }}
                    >
                        <p className="text-sm text-muted-foreground">
                            Scan the code with your app, or enter this key:{' '}
                            <code className="figure text-foreground break-all">{security.pending_secret}</code>
                        </p>
                        <Field label="Code from the app" error={confirm.errors.code}>
                            <Input
                                placeholder="123456"
                                inputMode="numeric"
                                autoComplete="one-time-code"
                                className="figure w-40 tracking-[0.3em]"
                                value={confirm.data.code}
                                onChange={(event) =>
                                    confirm.setData('code', event.target.value.replace(/\D/g, '').slice(0, 6))
                                }
                            />
                        </Field>
                        <Button
                            type="submit"
                            tone="primary"
                            loading={confirm.processing}
                            disabled={confirm.data.code.length !== 6}
                        >
                            Turn on
                        </Button>
                    </form>
                </div>
            )}

            {security.two_factor && (
                <div className="flex flex-wrap items-end justify-between gap-3">
                    <form
                        className="flex items-end gap-2"
                        onSubmit={(event) => {
                            event.preventDefault();
                            disable.delete(`${path}/two-factor`, { preserveScroll: true });
                        }}
                    >
                        <Field label="Current code from the app" error={disable.errors.code}>
                            <Input
                                placeholder="123456"
                                inputMode="numeric"
                                className="figure w-36 tracking-[0.3em]"
                                value={disable.data.code}
                                onChange={(event) =>
                                    disable.setData('code', event.target.value.replace(/\D/g, '').slice(0, 6))
                                }
                            />
                        </Field>
                        <Button
                            type="submit"
                            tone="ghost"
                            icon={<ShieldOff />}
                            disabled={disable.data.code.length !== 6}
                        >
                            Turn off
                        </Button>
                    </form>
                    <Button
                        icon={<RefreshCw />}
                        disabled={disable.data.code.length !== 6}
                        onClick={() => disable.post(`${path}/recovery-codes`, { preserveScroll: true })}
                    >
                        New recovery codes
                    </Button>
                </div>
            )}
        </Panel>
    );
}

export function PasskeysPanel({ security, path }: { security: Security; path: string }) {
    const [name, setName] = useState('');
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState<string | null>(null);
    const supported = passkeysSupported();

    const add = async () => {
        setError(null);
        setBusy(true);
        try {
            const response = await createPasskey(`${path}/passkeys/options`);
            router.post(
                `${path}/passkeys`,
                { name: name.trim() || 'Passkey', ...response },
                { preserveScroll: true, onSuccess: () => setName('') },
            );
        } catch (failure) {
            setError(
                failure instanceof RequestError || failure instanceof Error
                    ? failure.message
                    : 'The passkey was not added.',
            );
        } finally {
            setBusy(false);
        }
    };

    return (
        <Panel title="Passkeys" flush>
            <div className="flex flex-wrap items-end gap-2 border-b px-4 py-3">
                <p className="w-full text-sm text-muted-foreground">
                    Sign in with your fingerprint, face or device PIN instead of a password. A passkey also counts as
                    your second step.
                </p>
                <Input
                    dense
                    className="w-56"
                    placeholder="Name, such as Work laptop"
                    value={name}
                    onChange={(event) => setName(event.target.value)}
                />
                <Button size="sm" icon={<Fingerprint />} loading={busy} disabled={!supported} onClick={add}>
                    Add passkey
                </Button>
                {!supported && (
                    <span className="text-xs text-muted-foreground">This browser doesn't support passkeys.</span>
                )}
                {error && <span className="w-full text-xs text-destructive">{error}</span>}
            </div>
            {security.passkeys.length === 0 ? (
                <Empty title="No passkeys yet" />
            ) : (
                <ul>
                    {security.passkeys.map((passkey) => (
                        <li
                            key={passkey.id}
                            className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                        >
                            <Fingerprint className="size-4 text-muted-foreground" />
                            <div className="min-w-0 flex-1">
                                <p className="text-sm">{passkey.name}</p>
                                <p className="figure text-[11px] text-muted-foreground">
                                    Added {ago(passkey.created_at)}
                                    {passkey.last_used_at && `, last used ${ago(passkey.last_used_at)}`}
                                </p>
                            </div>
                            <RowActions
                                label={`Actions for ${passkey.name}`}
                                actions={[
                                    {
                                        label: 'Remove',
                                        icon: Trash2,
                                        destructive: true,
                                        onSelect: () =>
                                            router.delete(`${path}/passkeys/${passkey.id}`, { preserveScroll: true }),
                                        confirm: {
                                            title: `Remove ${passkey.name}?`,
                                            description: 'That device can no longer sign you in with it.',
                                            confirmLabel: 'Remove',
                                        },
                                    },
                                ]}
                            />
                        </li>
                    ))}
                </ul>
            )}
        </Panel>
    );
}

function device(agent: string | null): string {
    if (!agent) return 'Unknown device';
    const browser = /Edg\//.test(agent)
        ? 'Edge'
        : /Chrome\//.test(agent)
          ? 'Chrome'
          : /Firefox\//.test(agent)
            ? 'Firefox'
            : /Safari\//.test(agent)
              ? 'Safari'
              : 'Browser';
    const system = /iPhone|iPad/.test(agent)
        ? 'iOS'
        : /Android/.test(agent)
          ? 'Android'
          : /Mac OS/.test(agent)
            ? 'macOS'
            : /Windows/.test(agent)
              ? 'Windows'
              : /Linux/.test(agent)
                ? 'Linux'
                : '';
    return system ? `${browser} on ${system}` : browser;
}

export function SessionsPanel({ security, path }: { security: Security; path: string }) {
    return (
        <Panel
            title="Signed-in devices"
            flush
            actions={
                security.sessions.length > 1 && (
                    <ConfirmButton
                        icon={<LogOut />}
                        confirmLabel="Sign out others"
                        onConfirm={() => router.delete(`${path}/sessions`, { preserveScroll: true })}
                    >
                        Sign out others
                    </ConfirmButton>
                )
            }
        >
            {security.sessions.length === 0 ? (
                <p className="px-4 py-3 text-sm text-muted-foreground">
                    Device sessions show here when sessions are kept in the database.
                </p>
            ) : (
                <ul>
                    {security.sessions.map((session) => (
                        <li
                            key={session.id}
                            className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                        >
                            <Laptop className="size-4 text-muted-foreground" />
                            <div className="min-w-0 flex-1">
                                <p className="text-sm">
                                    {device(session.user_agent)}{' '}
                                    {session.current && <Badge tone="success">This device</Badge>}
                                </p>
                                <p className="figure text-[11px] text-muted-foreground">
                                    {session.ip_address ?? 'Unknown address'} - active {ago(session.last_activity)}
                                </p>
                            </div>
                            {!session.current && (
                                <RowActions
                                    label={`Actions for ${device(session.user_agent)}`}
                                    actions={[
                                        {
                                            label: 'Sign out this device',
                                            icon: LogOut,
                                            destructive: true,
                                            onSelect: () =>
                                                router.delete(`${path}/sessions/${session.id}`, {
                                                    preserveScroll: true,
                                                }),
                                            confirm: {
                                                title: 'Sign out this device?',
                                                description: `${device(session.user_agent)} will need to sign in again.`,
                                                confirmLabel: 'Sign out',
                                            },
                                        },
                                    ]}
                                />
                            )}
                        </li>
                    ))}
                </ul>
            )}
        </Panel>
    );
}

export interface BookingConnection {
    id: string;
    username: string | null;
    base_url: string;
    status: string;
    last_error: string | null;
    last_booking_at: string | null;
}

export function BookingPanel({ booking }: { booking: BookingConnection | null }) {
    const form = useForm({ api_key: '', base_url: '' });
    const [selfHosted, setSelfHosted] = useState(false);

    return (
        <Panel title="Cal.com" note="Bookings land on your contacts">
            {booking ? (
                <div className="flex flex-wrap items-center gap-3">
                    <CalendarCheck className="size-4 text-muted-foreground" />
                    <div className="min-w-0 flex-1">
                        <p className="text-sm">
                            {booking.username ?? 'Connected'}{' '}
                            <Badge tone={booking.status === 'active' ? 'success' : 'destructive'}>
                                {booking.status}
                            </Badge>
                        </p>
                        <p className="figure text-[11px] text-muted-foreground">
                            {booking.last_booking_at
                                ? `last booking ${ago(booking.last_booking_at)}`
                                : 'waiting for the first booking'}
                        </p>
                        {booking.last_error && <p className="text-xs text-destructive">{booking.last_error}</p>}
                    </div>
                    <ConfirmButton
                        icon={<Unlink />}
                        onConfirm={() => router.delete('/booking-connections', { preserveScroll: true })}
                    >
                        Disconnect
                    </ConfirmButton>
                </div>
            ) : (
                <form
                    className="space-y-3"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post('/booking-connections', { preserveScroll: true, onSuccess: () => form.reset() });
                    }}
                >
                    <p className="text-sm text-muted-foreground">
                        Paste an API key from Cal.com, Settings, Security. New, moved and canceled bookings then appear
                        as meetings on the right contact, and your booking links can go into messages.
                    </p>
                    <div className="grid gap-3 sm:grid-cols-[1fr_auto] sm:items-start">
                        <Field label="API key" error={form.errors.api_key}>
                            <Input
                                placeholder="cal_live_..."
                                type="password"
                                autoComplete="off"
                                value={form.data.api_key}
                                onChange={(event) => form.setData('api_key', event.target.value)}
                            />
                        </Field>
                        <FieldAction>
                            <Button
                                type="submit"
                                tone="primary"
                                icon={<Link2 />}
                                loading={form.processing}
                                disabled={!form.data.api_key.trim()}
                            >
                                Connect
                            </Button>
                        </FieldAction>
                    </div>
                    {selfHosted ? (
                        <Field label="Your Cal.com API address" error={form.errors.base_url}>
                            <Input
                                placeholder="https://cal.example.com/api"
                                value={form.data.base_url}
                                onChange={(event) => form.setData('base_url', event.target.value)}
                            />
                        </Field>
                    ) : (
                        <button
                            type="button"
                            className="text-xs text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
                            onClick={() => setSelfHosted(true)}
                        >
                            Self-hosted Cal.com?
                        </button>
                    )}
                </form>
            )}
        </Panel>
    );
}

export function MailboxesPanel({
    mailboxes,
    providers,
    path,
}: {
    mailboxes: MailboxConnection[];
    providers: Record<string, boolean>;
    path: string;
}) {
    const base = path.replace(/\/account$/, '');

    return (
        <Panel title="Connected mailboxes" flush note="Email and calendar sync">
            <div className="flex flex-wrap items-center gap-2 border-b px-4 py-3">
                <p className="w-full text-sm text-muted-foreground">
                    Mail and meetings with people already in your contacts are copied onto their timelines. Nothing else
                    is read into the CRM.
                </p>
                <Button
                    size="sm"
                    disabled={!providers.google}
                    onClick={() => router.get(`${base}/mailboxes/google/connect`)}
                >
                    Connect Google
                </Button>
                {!providers.google && (
                    <span className="text-xs text-muted-foreground">
                        Mailbox connections aren't set up on this server yet.
                    </span>
                )}
            </div>
            {mailboxes.length === 0 ? (
                <Empty title="No mailbox connected" />
            ) : (
                <ul>
                    {mailboxes.map((mailbox) => (
                        <li
                            key={mailbox.id}
                            className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                        >
                            <div className="min-w-0 flex-1">
                                <p className="text-sm">
                                    {mailbox.email}{' '}
                                    <Badge tone={mailbox.status === 'active' ? 'success' : 'destructive'}>
                                        {mailbox.status}
                                    </Badge>
                                </p>
                                <p className="figure text-[11px] text-muted-foreground">
                                    Google -{' '}
                                    {mailbox.calendar_synced_at
                                        ? `synced ${ago(mailbox.calendar_synced_at)}`
                                        : 'waiting for the first sync'}
                                </p>
                                {mailbox.last_error && <p className="text-xs text-destructive">{mailbox.last_error}</p>}
                            </div>
                            <RowActions
                                label={`Actions for ${mailbox.email}`}
                                actions={[
                                    {
                                        label: 'Sync now',
                                        icon: RefreshCw,
                                        onSelect: () =>
                                            router.post(
                                                `${base}/mailboxes/${mailbox.id}/sync`,
                                                {},
                                                { preserveScroll: true },
                                            ),
                                    },
                                    {
                                        label: 'Disconnect',
                                        icon: Trash2,
                                        destructive: true,
                                        onSelect: () =>
                                            router.delete(`${base}/mailboxes/${mailbox.id}`, { preserveScroll: true }),
                                        confirm: {
                                            title: `Disconnect ${mailbox.email}?`,
                                            description:
                                                'New mail and calendar events stop syncing. What already synced stays.',
                                            confirmLabel: 'Disconnect',
                                        },
                                    },
                                ]}
                            />
                        </li>
                    ))}
                </ul>
            )}
        </Panel>
    );
}
