import { Head, router, useForm } from '@inertiajs/react';
import { Camera, Check, KeyRound, Link2, Mail, Trash2, Unlink } from 'lucide-react';
import { type ReactNode, useRef, useState } from 'react';
import { ProviderMark, type SignInProvider } from '@/components/auth';
import {
    BookingPanel,
    type BookingConnection,
    MailboxesPanel,
    PasskeysPanel,
    type Security,
    SessionsPanel,
    TwoFactorPanel,
} from '@/components/security';
import { RequestError, postJSON } from '@/lib/http';
import type { MailboxConnection } from '@/types';
import {
    Avatar,
    Badge,
    Button,
    ConfirmButton,
    RowActions,
    cx,
    Field,
    FieldAction,
    Input,
    PageHeader,
    Panel,
    PasswordInput,
    Table,
    Td,
    Th,
} from '@/components/ui';
import { useShared, useTenant } from '@/layouts';

interface LinkedIdentity {
    id: string;
    provider: string;
    label: string;
    email: string | null;
}

interface Props {
    account: { name: string; email: string; phone: string | null };
    has_password: boolean;
    identities: LinkedIdentity[];
    providers: SignInProvider[];
    path: string;
    security?: Security;
    mailboxes: MailboxConnection[];
    mailbox_providers: Record<string, boolean>;
    notifications: NotificationPreference[];
    text_channels: TextChannels;
    booking?: BookingConnection | null;
    assistant: {
        telegram_linked: boolean;
        whatsapp_linked: boolean;
        telegram_available: boolean;
        whatsapp_available: boolean;
    };
}

export default function Account({
    account,
    has_password,
    identities,
    providers,
    path,
    security,
    mailboxes,
    mailbox_providers,
    notifications,
    text_channels,
    booking,
    assistant,
}: Props) {
    const tenant = useTenant();
    const profile = useForm({ name: account.name, phone: account.phone ?? '' });
    const unlinked = providers.filter(
        (provider) => !identities.some((identity) => identity.provider === provider.name),
    );

    return (
        <>
            <Head title="Your account" />
            <PageHeader eyebrow={tenant.name} title="Your account" />
            <div className="grid max-w-4xl gap-4 p-4 sm:p-6">
                <Panel title="Profile">
                    <PhotoField path={path} />
                    <form
                        className="grid gap-4 sm:grid-cols-[1fr_1fr_1fr_auto] sm:items-start"
                        onSubmit={(event) => {
                            event.preventDefault();
                            profile.put(path, { preserveScroll: true });
                        }}
                    >
                        <Field label="Name" error={profile.errors.name}>
                            <Input
                                placeholder="Your full name"
                                autoComplete="name"
                                value={profile.data.name}
                                onChange={(event) => profile.setData('name', event.target.value)}
                            />
                        </Field>
                        <Field label="Email">
                            <Input
                                placeholder="you@company.co.ke"
                                value={account.email}
                                disabled
                                readOnly
                                className="figure"
                            />
                        </Field>
                        <Field label="Phone" error={profile.errors.phone}>
                            <Input
                                type="tel"
                                placeholder="+254 712 345 678"
                                autoComplete="tel"
                                className="figure"
                                value={profile.data.phone}
                                onChange={(event) => profile.setData('phone', event.target.value)}
                            />
                        </Field>
                        <FieldAction>
                            <Button
                                type="submit"
                                tone="primary"
                                icon={<Check />}
                                loading={profile.processing}
                                disabled={!profile.isDirty}
                            >
                                Save
                            </Button>
                        </FieldAction>
                    </form>
                </Panel>

                <Panel title="Ways to sign in" flush>
                    <ul className="divide-y">
                        <Method
                            icon={<Mail className="size-[18px] text-muted-foreground" strokeWidth={1.75} />}
                            title="Email code"
                            detail={`A one-time code sent to ${account.email}`}
                            action={<Badge tone="success">Always on</Badge>}
                        />
                        {identities.map((identity) => (
                            <Method
                                key={identity.id}
                                icon={<ProviderMark name={identity.provider} />}
                                title={identity.label}
                                detail={identity.email ?? 'Linked'}
                                action={
                                    <RowActions
                                        label={`Actions for ${identity.label}`}
                                        actions={[
                                            {
                                                label: 'Unlink',
                                                icon: Unlink,
                                                destructive: true,
                                                onSelect: () =>
                                                    router.delete(`${path}/identities/${identity.id}`, {
                                                        preserveScroll: true,
                                                    }),
                                                confirm: {
                                                    title: `Unlink ${identity.label}?`,
                                                    description:
                                                        'You can still sign in with an email code, and link it again later.',
                                                    confirmLabel: 'Unlink',
                                                },
                                            },
                                        ]}
                                    />
                                }
                            />
                        ))}
                        {unlinked.map((provider) => (
                            <Method
                                key={provider.name}
                                icon={<ProviderMark name={provider.name} />}
                                title={provider.label}
                                detail="Not linked"
                                action={
                                    <a
                                        href={`/auth/${provider.name}/redirect?to=${encodeURIComponent(path)}`}
                                        className="inline-flex h-8 items-center gap-1.5 rounded-md border border-input bg-card px-2.5 text-xs font-medium hover:bg-accent [&_svg]:size-3.5"
                                    >
                                        <Link2 />
                                        Link
                                    </a>
                                }
                            />
                        ))}
                    </ul>
                </Panel>

                <PasswordPanel hasPassword={has_password} path={path} />
                <MailboxesPanel mailboxes={mailboxes} providers={mailbox_providers} path={path} />
                {booking !== undefined && <BookingPanel booking={booking} />}
                <AssistantChats assistant={assistant} />
                {security && (
                    <>
                        <TwoFactorPanel security={security} path={path} />
                        <PasskeysPanel security={security} path={path} />
                        <SessionsPanel security={security} path={path} />
                    </>
                )}
                <NotificationsPanel preferences={notifications} channels={text_channels} />
                <DeleteAccount path={path} />
            </div>
        </>
    );
}

interface NotificationPreference {
    kind: string;
    label: string;
    offers_in_app: boolean;
    offers_email: boolean;
    offers_text: boolean;
    in_app: boolean;
    email: boolean;
    sms: boolean;
    whatsapp: boolean;
    telegram: boolean;
}

interface TextChannels {
    sms: boolean;
    whatsapp: boolean;
    telegram: boolean;
}

function NotificationsPanel({
    preferences,
    channels,
}: {
    preferences: NotificationPreference[];
    channels: TextChannels;
}) {
    const save = (
        preference: NotificationPreference,
        change: Partial<Pick<NotificationPreference, 'in_app' | 'email' | 'sms' | 'whatsapp' | 'telegram'>>,
    ) =>
        router.put(
            '/notification-preferences',
            {
                kind: preference.kind,
                in_app: preference.in_app,
                email: preference.email,
                sms: preference.sms,
                whatsapp: preference.whatsapp,
                telegram: preference.telegram,
                ...change,
            },
            { preserveScroll: true },
        );
    const texts = [
        { key: 'sms', label: 'SMS', on: channels.sms },
        { key: 'whatsapp', label: 'WhatsApp', on: channels.whatsapp },
        { key: 'telegram', label: 'Telegram', on: channels.telegram },
    ] as const;

    return (
        <Panel title="Notifications" note="For this workspace" flush>
            <Table>
                <thead>
                    <tr>
                        <Th>When</Th>
                        <Th align="right">In the app</Th>
                        <Th align="right">Email</Th>
                        {texts.map(
                            (text) =>
                                text.on && (
                                    <Th key={text.key} align="right">
                                        {text.label}
                                    </Th>
                                ),
                        )}
                    </tr>
                </thead>
                <tbody>
                    {preferences.map((preference) => (
                        <tr key={preference.kind}>
                            <Td>{preference.label}</Td>
                            <Td align="right">
                                {preference.offers_in_app && (
                                    <input
                                        type="checkbox"
                                        aria-label={`${preference.label} in the app`}
                                        checked={preference.in_app}
                                        onChange={(event) => save(preference, { in_app: event.target.checked })}
                                    />
                                )}
                            </Td>
                            <Td align="right">
                                {preference.offers_email && (
                                    <input
                                        type="checkbox"
                                        aria-label={`${preference.label} by email`}
                                        checked={preference.email}
                                        onChange={(event) => save(preference, { email: event.target.checked })}
                                    />
                                )}
                            </Td>
                            {texts.map(
                                (text) =>
                                    text.on && (
                                        <Td key={text.key} align="right">
                                            {preference.offers_text && (
                                                <input
                                                    type="checkbox"
                                                    aria-label={`${preference.label} by ${text.label}`}
                                                    checked={preference[text.key]}
                                                    onChange={(event) =>
                                                        save(preference, { [text.key]: event.target.checked })
                                                    }
                                                />
                                            )}
                                        </Td>
                                    ),
                            )}
                        </tr>
                    ))}
                </tbody>
            </Table>
        </Panel>
    );
}

function DeleteAccount({ path }: { path: string }) {
    const form = useForm({ confirm: '' });

    return (
        <Panel
            title="Delete account"
            note="Your name and email leave every workspace; records you own pass to an owner"
        >
            <form
                className="grid gap-4 sm:grid-cols-[1fr_auto] sm:items-start"
                onSubmit={(event) => {
                    event.preventDefault();
                    form.delete(path);
                }}
            >
                <Field
                    label="Type DELETE to confirm"
                    error={form.errors.confirm}
                    hint="If you are the only owner of a workspace, hand it over or delete it first."
                >
                    <Input
                        placeholder="DELETE"
                        autoComplete="off"
                        value={form.data.confirm}
                        onChange={(event) => form.setData('confirm', event.target.value)}
                    />
                </Field>
                <FieldAction>
                    <Button
                        type="submit"
                        tone="danger"
                        icon={<Trash2 />}
                        loading={form.processing}
                        disabled={form.data.confirm.trim() !== 'DELETE'}
                    >
                        Delete
                    </Button>
                </FieldAction>
            </form>
        </Panel>
    );
}

function Method({
    icon,
    title,
    detail,
    action,
}: {
    icon: ReactNode;
    title: string;
    detail: string;
    action: ReactNode;
}) {
    return (
        <li className="flex min-h-14 items-center gap-3 px-4 py-2.5">
            <span className="flex size-[18px] shrink-0 items-center justify-center">{icon}</span>
            <div className="min-w-0 flex-1">
                <p className="text-sm font-medium">{title}</p>
                <p className="truncate text-xs text-muted-foreground">{detail}</p>
            </div>
            {action}
        </li>
    );
}

function PasswordPanel({ hasPassword, path }: { hasPassword: boolean; path: string }) {
    const form = useForm({ current_password: '', password: '' });

    const remove = () =>
        router.delete(`${path}/password`, {
            data: { current_password: form.data.current_password },
            preserveScroll: true,
            onSuccess: () => form.reset(),
            onError: (errors) => form.setError('current_password', errors.current_password ?? ''),
        });

    return (
        <Panel
            title="Password"
            note="Optional, and always followed by a second step"
            actions={
                hasPassword ? (
                    <ConfirmButton icon={<Trash2 />} onConfirm={remove}>
                        Remove
                    </ConfirmButton>
                ) : (
                    <Badge>None</Badge>
                )
            }
        >
            <form
                className={cx(
                    'grid gap-4 sm:items-start',
                    hasPassword ? 'sm:grid-cols-[1fr_1fr_auto]' : 'sm:grid-cols-[1fr_auto]',
                )}
                onSubmit={(event) => {
                    event.preventDefault();
                    form.put(`${path}/password`, { preserveScroll: true, onSuccess: () => form.reset() });
                }}
            >
                {hasPassword && (
                    <Field label="Current password" error={form.errors.current_password}>
                        <PasswordInput
                            placeholder="Current password"
                            autoComplete="current-password"
                            value={form.data.current_password}
                            onChange={(event) => form.setData('current_password', event.target.value)}
                        />
                    </Field>
                )}
                <Field label={hasPassword ? 'New password' : 'Password'} error={form.errors.password}>
                    <PasswordInput
                        placeholder="At least 10 characters"
                        autoComplete="new-password"
                        value={form.data.password}
                        onChange={(event) => form.setData('password', event.target.value)}
                    />
                </Field>
                <FieldAction>
                    <Button
                        type="submit"
                        tone="primary"
                        icon={<KeyRound />}
                        loading={form.processing}
                        disabled={form.data.password === ''}
                    >
                        {hasPassword ? 'Update' : 'Set'}
                    </Button>
                </FieldAction>
            </form>
        </Panel>
    );
}

function PhotoField({ path }: { path: string }) {
    const user = useShared().auth.user;
    const picker = useRef<HTMLInputElement>(null);
    const upload = useForm<{ photo: File | null }>({ photo: null });

    if (!user) return null;

    return (
        <div className="mb-5 flex items-center gap-4 border-b pb-5">
            <Avatar user={user} size="xl" />
            <div className="min-w-0 flex-1 space-y-2">
                <p className="text-sm text-muted-foreground">
                    A photo helps your team spot what is yours on the board and in lists. JPG, PNG or WebP, up to 4 MB.
                </p>
                <div className="flex flex-wrap gap-2">
                    <input
                        ref={picker}
                        type="file"
                        accept="image/jpeg,image/png,image/webp"
                        className="hidden"
                        aria-label="Choose a photo"
                        onChange={(event) => {
                            const photo = event.target.files?.[0];
                            event.target.value = '';
                            if (!photo) return;
                            upload.transform(() => ({ photo }));
                            upload.post(`${path}/avatar`, { preserveScroll: true, forceFormData: true });
                        }}
                    />
                    <Button
                        size="sm"
                        icon={<Camera />}
                        loading={upload.processing}
                        onClick={() => picker.current?.click()}
                    >
                        {user.avatar ? 'Change photo' : 'Upload photo'}
                    </Button>
                    {user.avatar && (
                        <ConfirmButton
                            size="sm"
                            icon={<Trash2 />}
                            confirmLabel="Remove"
                            onConfirm={() => router.delete(`${path}/avatar`, { preserveScroll: true })}
                        >
                            Remove
                        </ConfirmButton>
                    )}
                </div>
                {upload.errors.photo && <p className="text-xs text-destructive">{upload.errors.photo}</p>}
            </div>
        </div>
    );
}

function AssistantChats({ assistant }: { assistant: Props['assistant'] }) {
    const [link, setLink] = useState<{ channel: string; code: string; url: string; number?: string } | null>(null);
    const [error, setError] = useState<string | null>(null);
    if (!assistant.telegram_available && !assistant.whatsapp_available) return null;

    const start = async (channel: 'telegram' | 'whatsapp') => {
        setError(null);
        try {
            const made = await postJSON<{ code: string; url: string; number?: string }>('/account/assistant-links', {
                channel,
            });
            setLink({ channel, ...made });
            window.open(made.url, '_blank', 'noopener');
        } catch (failure) {
            setError(failure instanceof RequestError ? failure.message : 'The link could not be made.');
        }
    };
    const rows = [
        {
            channel: 'whatsapp' as const,
            label: 'WhatsApp',
            available: assistant.whatsapp_available,
            linked: assistant.whatsapp_linked,
        },
        {
            channel: 'telegram' as const,
            label: 'Telegram',
            available: assistant.telegram_available,
            linked: assistant.telegram_linked,
        },
    ].filter((row) => row.available);

    return (
        <Panel title="Talk to the assistant" note="From your phone, in your current workspace">
            <div className="space-y-3 text-sm">
                <p className="text-muted-foreground">
                    Send a text or a question and it answers as in Ask: look things up, or tell it what changed and
                    confirm with YES. Turn on morning briefs and alerts for these apps under Notifications below.
                </p>
                <ul className="divide-y rounded-md border">
                    {rows.map((row) => (
                        <li key={row.channel} className="flex items-center gap-2 px-3 py-2">
                            <span className="flex-1">{row.label}</span>
                            {row.linked ? (
                                <>
                                    <Badge tone="success">Linked</Badge>
                                    <Button
                                        size="sm"
                                        tone="ghost"
                                        icon={<Unlink />}
                                        onClick={() =>
                                            router.delete(`/account/assistant-links/${row.channel}`, {
                                                preserveScroll: true,
                                            })
                                        }
                                    >
                                        Unlink
                                    </Button>
                                </>
                            ) : (
                                <Button size="sm" icon={<Link2 />} onClick={() => void start(row.channel)}>
                                    Link
                                </Button>
                            )}
                        </li>
                    ))}
                </ul>
                {link && (
                    <p className="text-xs text-muted-foreground">
                        {link.channel === 'whatsapp'
                            ? `Send "LINK ${link.code}" to ${link.number} from your phone. `
                            : `Press Start in the Telegram chat that opened, or send "/start LINK-${link.code}". `}
                        The code works for 30 minutes.{' '}
                        <a href={link.url} target="_blank" rel="noreferrer" className="text-primary hover:underline">
                            Open again
                        </a>
                    </p>
                )}
                {error && <p className="text-xs text-destructive">{error}</p>}
            </div>
        </Panel>
    );
}
