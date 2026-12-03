import { Head, router, useForm, usePage } from '@inertiajs/react';
import {
    ChevronDown,
    ChevronRight,
    Copy,
    KeyRound,
    Pause,
    Pencil,
    Play,
    Plus,
    RotateCcw,
    Trash2,
    Webhook,
} from 'lucide-react';
import { useState } from 'react';
import {
    Badge,
    Button,
    ConfirmButton,
    Dialog,
    Empty,
    Field,
    Input,
    PageHeader,
    Panel,
    Select,
    cx,
} from '@/components/ui';
import { ago, dateTime } from '@/lib/format';
import { SettingsTabs, useShared, useTenant } from '@/layouts';
import type { Choice, User } from '@/types';

type Visibility = 'everyone' | 'team' | 'own';

interface TeamView {
    id: string;
    name: string;
    member_ids: string[];
}

interface Token {
    id: string;
    name: string;
    prefix: string;
    ability: 'read' | 'write' | 'scim';
    last_used_at: string | null;
    expires_at: string | null;
    created_at: string;
    user?: User;
}

interface Delivery {
    id: string;
    event_type: string;
    status: 'pending' | 'delivered' | 'failed';
    attempts: number;
    response_status: number | null;
    last_error: string | null;
    created_at: string;
}

interface WebhookView {
    id: string;
    url: string;
    description: string | null;
    events: string;
    disabled_at: string | null;
    created_at: string;
    deliveries: Delivery[];
}

interface SSO {
    issuer: string;
    client_id: string;
    email_domain: string;
    default_role: 'admin' | 'member';
    enforced: boolean;
}

interface Props {
    visibility: Visibility;
    teams: TeamView[];
    members: Choice[];
    tokens: Token[];
    webhooks: WebhookView[];
    sso: SSO | null;
    event_types: string[];
    can_manage: boolean;
    api_url: string;
    mcp_url: string;
    scim_url: string;
}

const visibilities: Array<{ value: Visibility; label: string; hint: string }> = [
    {
        value: 'everyone',
        label: 'Everyone sees everything',
        hint: 'Every member sees every deal, account and partner.',
    },
    {
        value: 'team',
        label: 'Teams see their own',
        hint: 'Members see records owned by themselves or their teammates, and unowned records.',
    },
    { value: 'own', label: 'Members see their own', hint: 'Members see only records they own, and unowned records.' },
];

export default function AccessSettings(props: Props) {
    const { flash } = usePage();
    const newToken = (flash as Record<string, unknown> | undefined)?.new_token;
    const secret = (flash as Record<string, unknown> | undefined)?.webhook_secret;

    return (
        <>
            <Head title="Access and integrations" />
            <PageHeader eyebrow="Settings" title="Access and integrations">
                <SettingsTabs current="access" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                {props.can_manage && <VisibilityPanel current={props.visibility} />}
                {props.can_manage && <TeamsPanel teams={props.teams} members={props.members} />}
                {typeof newToken === 'string' && (
                    <Reveal title="Your new token" value={newToken} note="Copy it now. It won't be shown again." />
                )}
                <TokensPanel
                    tokens={props.tokens}
                    apiUrl={props.api_url}
                    mcpUrl={props.mcp_url}
                    canManage={props.can_manage}
                />
                {typeof secret === 'string' && (
                    <Reveal
                        title="Webhook signing secret"
                        value={secret}
                        note="Verify the Noria-Signature header with it. It won't be shown again."
                    />
                )}
                {props.can_manage && <WebhooksPanel webhooks={props.webhooks} eventTypes={props.event_types} />}
                {props.can_manage && <SSOPanel sso={props.sso} scimUrl={props.scim_url} />}
            </div>
        </>
    );
}

function Reveal({ title, value, note }: { title: string; value: string; note: string }) {
    return (
        <div className="rounded-lg border border-warning/40 bg-warning/10 p-4">
            <p className="text-sm font-medium">{title}</p>
            <div className="mt-2 flex items-center gap-2">
                <code className="figure min-w-0 flex-1 truncate rounded-md border bg-card px-3 py-2 text-sm">
                    {value}
                </code>
                <Button icon={<Copy />} onClick={() => navigator.clipboard?.writeText(value)}>
                    Copy
                </Button>
            </div>
            <p className="mt-2 text-xs text-muted-foreground">{note}</p>
        </div>
    );
}

function VisibilityPanel({ current }: { current: Visibility }) {
    const tenant = useTenant();

    return (
        <Panel title="Who sees what" note="Owners and admins always see everything">
            <div className="grid gap-2 sm:grid-cols-3">
                {visibilities.map((option) => (
                    <button
                        key={option.value}
                        type="button"
                        onClick={() =>
                            router.put(
                                tenant.path('/visibility'),
                                { visibility: option.value },
                                { preserveScroll: true },
                            )
                        }
                        className={cx(
                            'rounded-md border p-3 text-left transition-colors',
                            option.value === current ? 'border-primary bg-primary/5' : 'hover:bg-accent',
                        )}
                    >
                        <span className="block text-sm font-medium">{option.label}</span>
                        <span className="mt-1 block text-xs text-muted-foreground">{option.hint}</span>
                    </button>
                ))}
            </div>
        </Panel>
    );
}

function TeamsPanel({ teams, members }: { teams: TeamView[]; members: Choice[] }) {
    const tenant = useTenant();
    const [editing, setEditing] = useState<TeamView | 'new' | null>(null);
    const names = new Map(members.map((member) => [member.id, member.label]));

    return (
        <Panel
            title="Teams"
            flush
            actions={
                <Button size="sm" icon={<Plus />} onClick={() => setEditing('new')}>
                    Add team
                </Button>
            }
        >
            {teams.length === 0 ? (
                <Empty title="No teams yet">
                    Teams group members, so team visibility can share records between them.
                </Empty>
            ) : (
                <ul>
                    {teams.map((team) => (
                        <li
                            key={team.id}
                            className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                        >
                            <div className="min-w-0 flex-1">
                                <p className="text-sm font-medium">{team.name}</p>
                                <p className="truncate text-xs text-muted-foreground">
                                    {team.member_ids
                                        .map((id) => names.get(id))
                                        .filter(Boolean)
                                        .join(', ') || 'No members'}
                                </p>
                            </div>
                            <Button size="sm" tone="ghost" icon={<Pencil />} onClick={() => setEditing(team)}>
                                Edit
                            </Button>
                            <ConfirmButton
                                icon={<Trash2 />}
                                aria-label={`Remove ${team.name}`}
                                onConfirm={() =>
                                    router.delete(tenant.path(`/teams/${team.id}`), { preserveScroll: true })
                                }
                            />
                        </li>
                    ))}
                </ul>
            )}
            <Dialog
                open={editing !== null}
                onClose={() => setEditing(null)}
                title={editing === 'new' ? 'New team' : 'Edit team'}
            >
                {editing !== null && (
                    <TeamForm
                        team={editing === 'new' ? null : editing}
                        members={members}
                        onDone={() => setEditing(null)}
                    />
                )}
            </Dialog>
        </Panel>
    );
}

function TeamForm({ team, members, onDone }: { team: TeamView | null; members: Choice[]; onDone: () => void }) {
    const tenant = useTenant();
    const form = useForm({ name: team?.name ?? '', member_ids: team?.member_ids ?? [] });

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                const options = { preserveScroll: true, onSuccess: onDone };
                if (team) form.put(tenant.path(`/teams/${team.id}`), options);
                else form.post(tenant.path('/teams'), options);
            }}
        >
            <Field label="Name" error={form.errors.name}>
                <Input
                    autoFocus
                    value={form.data.name}
                    onChange={(event) => form.setData('name', event.target.value)}
                />
            </Field>
            <Field label="Members" error={form.errors.member_ids}>
                <div className="max-h-64 space-y-1.5 overflow-y-auto rounded-md border border-input px-3 py-2">
                    {members.map((member) => (
                        <label key={member.id} className="flex items-center gap-2 text-sm">
                            <input
                                type="checkbox"
                                checked={form.data.member_ids.includes(member.id)}
                                onChange={(event) =>
                                    form.setData(
                                        'member_ids',
                                        event.target.checked
                                            ? [...form.data.member_ids, member.id]
                                            : form.data.member_ids.filter((id) => id !== member.id),
                                    )
                                }
                            />
                            {member.label}
                            <span className="text-xs text-muted-foreground">{member.hint}</span>
                        </label>
                    ))}
                </div>
            </Field>
            <div className="flex justify-end">
                <Button type="submit" tone="primary" loading={form.processing} disabled={!form.data.name.trim()}>
                    Save
                </Button>
            </div>
        </form>
    );
}

function TokensPanel({
    tokens,
    apiUrl,
    mcpUrl,
    canManage,
}: {
    tokens: Token[];
    apiUrl: string;
    mcpUrl: string;
    canManage: boolean;
}) {
    const tenant = useTenant();
    const form = useForm({ name: '', ability: 'read', expires_in_days: '' });

    return (
        <Panel title="API tokens" flush note="For scripts, integrations and AI assistants">
            <div className="space-y-1 border-b px-4 py-3 text-sm text-muted-foreground">
                <p>
                    REST API: <code className="figure text-foreground">{apiUrl}</code>
                </p>
                <p>
                    MCP server for AI assistants: <code className="figure text-foreground">{mcpUrl}</code>
                </p>
                <p>
                    Send the token as a Bearer token. Read tokens can only look; write tokens can change records as you.
                </p>
            </div>
            <form
                className="flex flex-wrap items-end gap-2 border-b px-4 py-3"
                onSubmit={(event) => {
                    event.preventDefault();
                    form.transform((data) => ({
                        ...data,
                        expires_in_days: data.expires_in_days ? Number(data.expires_in_days) : null,
                    }));
                    form.post(tenant.path('/tokens'), { preserveScroll: true, onSuccess: () => form.reset() });
                }}
            >
                <Field label="Name" error={form.errors.name}>
                    <Input
                        dense
                        className="w-52"
                        placeholder="Zapier"
                        value={form.data.name}
                        onChange={(event) => form.setData('name', event.target.value)}
                    />
                </Field>
                <Field label="Access">
                    <Select
                        dense
                        value={form.data.ability}
                        onChange={(event) => form.setData('ability', event.target.value)}
                    >
                        <option value="read">Read</option>
                        <option value="write">Read and write</option>
                    </Select>
                </Field>
                <Field label="Expires">
                    <Select
                        dense
                        value={form.data.expires_in_days}
                        onChange={(event) => form.setData('expires_in_days', event.target.value)}
                    >
                        <option value="">Never</option>
                        <option value="30">In 30 days</option>
                        <option value="90">In 90 days</option>
                        <option value="365">In a year</option>
                    </Select>
                </Field>
                <Button
                    size="sm"
                    type="submit"
                    icon={<KeyRound />}
                    loading={form.processing}
                    disabled={!form.data.name.trim()}
                >
                    Create token
                </Button>
            </form>
            {tokens.length === 0 ? (
                <Empty title="No tokens yet" />
            ) : (
                <ul>
                    {tokens.map((token) => (
                        <li
                            key={token.id}
                            className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                        >
                            <div className="min-w-0 flex-1">
                                <p className="text-sm">
                                    {token.name}{' '}
                                    <Badge tone={token.ability === 'read' ? 'neutral' : 'primary'}>
                                        {token.ability}
                                    </Badge>
                                </p>
                                <p className="figure text-[11px] text-muted-foreground">
                                    {token.prefix}... {canManage && token.user && `- ${token.user.name} `}- created{' '}
                                    {ago(token.created_at)}
                                    {token.last_used_at ? `, used ${ago(token.last_used_at)}` : ', never used'}
                                    {token.expires_at && `, expires ${dateTime(token.expires_at, tenant.timezone)}`}
                                </p>
                            </div>
                            <ConfirmButton
                                icon={<Trash2 />}
                                confirmLabel="Revoke"
                                onConfirm={() =>
                                    router.delete(tenant.path(`/tokens/${token.id}`), { preserveScroll: true })
                                }
                            >
                                Revoke
                            </ConfirmButton>
                        </li>
                    ))}
                </ul>
            )}
        </Panel>
    );
}

function WebhooksPanel({ webhooks, eventTypes }: { webhooks: WebhookView[]; eventTypes: string[] }) {
    const tenant = useTenant();
    const [editing, setEditing] = useState<WebhookView | 'new' | null>(null);
    const [open, setOpen] = useState<string | null>(null);

    return (
        <Panel
            title="Webhooks"
            flush
            note="Signed POSTs to your systems when records change"
            actions={
                <Button size="sm" icon={<Plus />} onClick={() => setEditing('new')}>
                    Add endpoint
                </Button>
            }
        >
            {webhooks.length === 0 ? (
                <Empty title="No webhooks yet" />
            ) : (
                <ul>
                    {webhooks.map((hook) => (
                        <li key={hook.id} className="border-b border-rule last:border-0">
                            <div className="flex items-center gap-3 px-4 py-2.5">
                                <button
                                    type="button"
                                    aria-label="Show deliveries"
                                    onClick={() => setOpen(open === hook.id ? null : hook.id)}
                                >
                                    {open === hook.id ? (
                                        <ChevronDown className="size-4" />
                                    ) : (
                                        <ChevronRight className="size-4" />
                                    )}
                                </button>
                                <Webhook className="size-4 text-muted-foreground" />
                                <div className="min-w-0 flex-1">
                                    <p className="figure truncate text-sm">{hook.url}</p>
                                    <p className="truncate text-xs text-muted-foreground">
                                        {hook.description ? `${hook.description} - ` : ''}
                                        {hook.events.split(',').join(', ')}
                                    </p>
                                </div>
                                {hook.disabled_at && <Badge tone="warning">Paused</Badge>}
                                <Button
                                    size="sm"
                                    tone="ghost"
                                    aria-label={hook.disabled_at ? 'Resume' : 'Pause'}
                                    onClick={() =>
                                        router.put(
                                            tenant.path(`/webhooks/${hook.id}`),
                                            {
                                                url: hook.url,
                                                description: hook.description,
                                                events: hook.events.split(','),
                                                active: !!hook.disabled_at,
                                            },
                                            { preserveScroll: true },
                                        )
                                    }
                                >
                                    {hook.disabled_at ? <Play className="size-3.5" /> : <Pause className="size-3.5" />}
                                </Button>
                                <Button size="sm" tone="ghost" icon={<Pencil />} onClick={() => setEditing(hook)}>
                                    Edit
                                </Button>
                                <ConfirmButton
                                    icon={<Trash2 />}
                                    aria-label="Remove webhook"
                                    onConfirm={() =>
                                        router.delete(tenant.path(`/webhooks/${hook.id}`), { preserveScroll: true })
                                    }
                                />
                            </div>
                            {open === hook.id && (
                                <div className="border-t bg-background/50 px-4 py-2">
                                    {hook.deliveries.length === 0 ? (
                                        <p className="py-2 text-xs text-muted-foreground">No deliveries yet.</p>
                                    ) : (
                                        <table className="w-full text-xs">
                                            <tbody>
                                                {hook.deliveries.map((delivery) => (
                                                    <tr
                                                        key={delivery.id}
                                                        className="border-b border-rule last:border-0"
                                                    >
                                                        <td className="py-1.5 pr-3">{delivery.event_type}</td>
                                                        <td className="py-1.5 pr-3">
                                                            <Badge
                                                                tone={
                                                                    delivery.status === 'delivered'
                                                                        ? 'success'
                                                                        : delivery.status === 'failed'
                                                                          ? 'destructive'
                                                                          : 'warning'
                                                                }
                                                            >
                                                                {delivery.status}
                                                            </Badge>
                                                        </td>
                                                        <td className="figure py-1.5 pr-3 text-muted-foreground">
                                                            {delivery.response_status ?? '-'} after{' '}
                                                            {delivery.attempts === 1
                                                                ? '1 try'
                                                                : `${delivery.attempts} tries`}
                                                        </td>
                                                        <td
                                                            className="max-w-64 truncate py-1.5 pr-3 text-muted-foreground"
                                                            title={delivery.last_error ?? ''}
                                                        >
                                                            {delivery.last_error}
                                                        </td>
                                                        <td className="figure py-1.5 pr-3 text-muted-foreground">
                                                            {ago(delivery.created_at)}
                                                        </td>
                                                        <td className="py-1.5 text-right">
                                                            {delivery.status !== 'delivered' && (
                                                                <Button
                                                                    size="sm"
                                                                    tone="ghost"
                                                                    icon={<RotateCcw />}
                                                                    onClick={() =>
                                                                        router.post(
                                                                            tenant.path(
                                                                                `/webhook-deliveries/${delivery.id}/retry`,
                                                                            ),
                                                                            {},
                                                                            { preserveScroll: true },
                                                                        )
                                                                    }
                                                                >
                                                                    Retry
                                                                </Button>
                                                            )}
                                                        </td>
                                                    </tr>
                                                ))}
                                            </tbody>
                                        </table>
                                    )}
                                </div>
                            )}
                        </li>
                    ))}
                </ul>
            )}
            <Dialog
                open={editing !== null}
                onClose={() => setEditing(null)}
                title={editing === 'new' ? 'New webhook' : 'Edit webhook'}
                wide
            >
                {editing !== null && (
                    <WebhookForm
                        hook={editing === 'new' ? null : editing}
                        eventTypes={eventTypes}
                        onDone={() => setEditing(null)}
                    />
                )}
            </Dialog>
        </Panel>
    );
}

function WebhookForm({
    hook,
    eventTypes,
    onDone,
}: {
    hook: WebhookView | null;
    eventTypes: string[];
    onDone: () => void;
}) {
    const tenant = useTenant();
    const { errors } = useShared();
    const form = useForm({
        url: hook?.url ?? '',
        description: hook?.description ?? '',
        events: hook ? hook.events.split(',') : ['*'],
    });
    const all = form.data.events.includes('*');
    const toggle = (type: string, on: boolean) =>
        form.setData(
            'events',
            on
                ? [...form.data.events.filter((event) => event !== '*'), type]
                : form.data.events.filter((event) => event !== type),
        );

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                const options = { preserveScroll: true, onSuccess: onDone };
                if (hook) form.put(tenant.path(`/webhooks/${hook.id}`), options);
                else form.post(tenant.path('/webhooks'), options);
            }}
        >
            <Field label="Endpoint URL" error={form.errors.url}>
                <Input
                    type="url"
                    placeholder="https://example.com/hooks/crm"
                    value={form.data.url}
                    onChange={(event) => form.setData('url', event.target.value)}
                />
            </Field>
            <Field label="Description" error={form.errors.description}>
                <Input
                    value={form.data.description}
                    onChange={(event) => form.setData('description', event.target.value)}
                />
            </Field>
            <Field
                label="Events"
                error={errors.events ?? Object.entries(errors).find(([key]) => key.startsWith('events.'))?.[1]}
            >
                <div className="space-y-2 rounded-md border border-input p-3">
                    <label className="flex items-center gap-2 text-sm font-medium">
                        <input
                            type="checkbox"
                            checked={all}
                            onChange={(event) => form.setData('events', event.target.checked ? ['*'] : [])}
                        />
                        Every event
                    </label>
                    {!all && (
                        <div className="grid max-h-64 grid-cols-2 gap-x-4 gap-y-1 overflow-y-auto sm:grid-cols-3">
                            {eventTypes.map((type) => (
                                <label key={type} className="figure flex items-center gap-2 text-xs">
                                    <input
                                        type="checkbox"
                                        checked={form.data.events.includes(type)}
                                        onChange={(event) => toggle(type, event.target.checked)}
                                    />
                                    {type}
                                </label>
                            ))}
                        </div>
                    )}
                </div>
            </Field>
            <div className="flex justify-end">
                <Button
                    type="submit"
                    tone="primary"
                    loading={form.processing}
                    disabled={!form.data.url || form.data.events.length === 0}
                >
                    Save
                </Button>
            </div>
        </form>
    );
}

function SSOPanel({ sso, scimUrl }: { sso: SSO | null; scimUrl: string }) {
    const tenant = useTenant();
    const form = useForm({
        issuer: sso?.issuer ?? '',
        client_id: sso?.client_id ?? '',
        client_secret: '',
        email_domain: sso?.email_domain ?? '',
        default_role: sso?.default_role ?? 'member',
        enforced: sso?.enforced ?? false,
    });
    const callback = `${typeof window === 'undefined' ? '' : window.location.origin}/sso/callback`;

    return (
        <Panel title="Single sign-on and provisioning" note="OpenID Connect and SCIM 2.0">
            <form
                className="grid gap-3 sm:grid-cols-2"
                onSubmit={(event) => {
                    event.preventDefault();
                    form.transform((data) => ({ ...data, client_secret: data.client_secret || null }));
                    form.put(tenant.path('/sso'), {
                        preserveScroll: true,
                        onSuccess: () => form.setData('client_secret', ''),
                    });
                }}
            >
                <Field label="Issuer URL" error={form.errors.issuer} hint="Such as https://your-org.okta.com">
                    <Input value={form.data.issuer} onChange={(event) => form.setData('issuer', event.target.value)} />
                </Field>
                <Field label="Email domain" error={form.errors.email_domain}>
                    <Input
                        placeholder="company.co.ke"
                        value={form.data.email_domain}
                        onChange={(event) => form.setData('email_domain', event.target.value)}
                    />
                </Field>
                <Field label="Client ID" error={form.errors.client_id}>
                    <Input
                        value={form.data.client_id}
                        onChange={(event) => form.setData('client_id', event.target.value)}
                    />
                </Field>
                <Field
                    label="Client secret"
                    error={form.errors.client_secret}
                    hint={sso ? 'Leave blank to keep the current secret.' : undefined}
                >
                    <Input
                        type="password"
                        value={form.data.client_secret}
                        onChange={(event) => form.setData('client_secret', event.target.value)}
                    />
                </Field>
                <Field label="New members join as">
                    <Select
                        value={form.data.default_role}
                        onChange={(event) => form.setData('default_role', event.target.value as 'admin' | 'member')}
                    >
                        <option value="member">Member</option>
                        <option value="admin">Admin</option>
                    </Select>
                </Field>
                <label className="flex items-center gap-2 self-end pb-2 text-sm">
                    <input
                        type="checkbox"
                        checked={form.data.enforced}
                        onChange={(event) => form.setData('enforced', event.target.checked)}
                    />
                    Require single sign-on for this domain
                </label>
                <p className="text-xs text-muted-foreground sm:col-span-2">
                    Redirect URI for your identity provider: <code className="figure text-foreground">{callback}</code>
                </p>
                <div className="flex justify-between gap-2 sm:col-span-2">
                    {sso ? (
                        <ConfirmButton
                            icon={<Trash2 />}
                            onConfirm={() => router.delete(tenant.path('/sso'), { preserveScroll: true })}
                        >
                            Remove
                        </ConfirmButton>
                    ) : (
                        <span />
                    )}
                    <Button type="submit" tone="primary" loading={form.processing}>
                        Save
                    </Button>
                </div>
            </form>
            <div className="mt-4 flex flex-wrap items-center justify-between gap-3 border-t pt-4">
                <p className="text-sm text-muted-foreground">
                    SCIM base URL: <code className="figure text-foreground">{scimUrl}</code>. Create a SCIM token for
                    your identity provider to add, update and remove members and teams.
                </p>
                <Button
                    size="sm"
                    icon={<KeyRound />}
                    onClick={() =>
                        router.post(
                            tenant.path('/tokens'),
                            { name: 'SCIM provisioning', ability: 'scim' },
                            { preserveScroll: true },
                        )
                    }
                >
                    Create SCIM token
                </Button>
            </div>
        </Panel>
    );
}
