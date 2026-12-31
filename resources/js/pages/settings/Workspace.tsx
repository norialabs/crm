import { Head, Link, router, useForm, usePage } from '@inertiajs/react';
import { Check, Copy, Crown, LogOut, Mail, Plus, Send, Trash2, Upload, UserMinus, X } from 'lucide-react';
import { WorkspaceMark, brandStyle, type WorkspaceBrand } from '@/components/brand';
import { useEffect, useMemo, useState } from 'react';
import {
    ActionsTd,
    Avatar,
    ActionsTh,
    Badge,
    Button,
    ConfirmButton,
    Field,
    FieldAction,
    Input,
    PageHeader,
    Panel,
    PasswordInput,
    RowActions,
    Select,
    Table,
    Td,
    Textarea,
    Th,
} from '@/components/ui';
import { ago, currencySymbol, date } from '@/lib/format';
import { confirmFirst, postJSON, workspaceHeader } from '@/lib/http';
import { SettingsTabs, useTenant } from '@/layouts';
import type { ModuleDefinition, Plan, PlanSpec, Role, Workspace, WorkspaceFeatures } from '@/types';
import { phoneActions } from '@/components/messages';

interface Member {
    id: string;
    user_id: string;
    name: string;
    email: string;
    phone: string | null;
    avatar: string | null;
    role: Role;
    joined_at: string;
}

interface Invitation {
    id: string;
    email: string;
    role: Role;
    expires_at: string;
    created_at: string;
    inviter?: { name: string };
}

interface Rate {
    currency: string;
    rate: string;
    deals: number;
}

interface ChannelConnectionItem {
    id: string;
    channel: 'email' | 'sms' | 'whatsapp' | 'telegram';
    provider: string;
    name: string;
    sender: string;
    is_default: boolean;
    enabled: boolean;
    status: string;
    config?: Record<string, unknown>;
    verified_at: string | null;
    last_error: string | null;
}

interface Props {
    brand: WorkspaceBrand;
    rates: Rate[];
    currencies: string[];
    channel_connections: ChannelConnectionItem[];
    workspace: Workspace;
    modules: ModuleDefinition[];
    module_plans: Record<string, Plan>;
    plan_spec: PlanSpec;
    seat_limit: number;
    members: Member[];
    invitations: Invitation[];
    messaging: {
        reach_hook: string;
        has_reach_secret: boolean;
        whatsapp_ready: boolean;
        native: Record<NativeChannel, NativeConnection>;
    };
    ai: {
        configured: boolean;
        provider: AIProvider;
        providers: Array<{ id: AIProvider; server: boolean; own_key: boolean; available: boolean }>;
        enabled: boolean;
        model: string | null;
        quick_model: string | null;
        applies_changes: boolean;
        sends_messages: boolean;
        budget_minor: number | null;
        budget_currency: string;
        plan_budget_minor: number;
        topup_minor: number;
        spent_kes: number;
        using_own_key: boolean;
        models: AIModel[];
        usage: Array<{ feature: string; model: string; calls: number; input_tokens: number; output_tokens: number }>;
    };
    privacy: {
        message_retention_days: number | null;
        outreach_needs_consent: boolean;
        requests: Array<{
            id: string;
            contact_id: string;
            kind: 'access' | 'erasure';
            note: string | null;
            completed_at: string;
            handler?: { name: string };
        }>;
    };
}

interface AIModel {
    id: string;
    name: string;
    provider: string;
    input_price: number;
    output_price: number;
    priced: boolean;
}

const roles: Role[] = ['owner', 'admin', 'member'];

type AIProvider = 'openrouter' | 'anthropic' | 'openai';

const providerNames: Record<string, string> = {
    openrouter: 'OpenRouter',
    openai: 'OpenAI',
    anthropic: 'Anthropic',
    google: 'Google',
    deepseek: 'DeepSeek',
};

const topicFields = [
    ['telegram_deals_topic', 'Deals topic'],
    ['telegram_partners_topic', 'Partners topic'],
    ['telegram_commissions_topic', 'Commissions topic'],
    ['telegram_team_topic', 'Team topic'],
    ['telegram_automations_topic', 'Automations topic'],
] as const;

function perMillion(price: number) {
    return `${currencySymbol('USD')}${price < 1 ? price.toFixed(3).replace(/0$/, '') : price.toFixed(2)}`;
}

export default function WorkspaceSettings({
    brand,
    rates,
    currencies,
    channel_connections,
    workspace,
    modules,
    module_plans,
    plan_spec,
    seat_limit,
    members,
    invitations,
    messaging,
    ai,
    privacy,
}: Props) {
    const tenant = useTenant();
    const canManage = tenant.role !== 'member';
    const page = usePage();
    const invitationUrl = (page.flash as Record<string, unknown> | undefined)?.invitation_url;
    const errors = page.props.errors as Record<string, string>;

    const general = useForm({
        name: workspace.name,
        timezone: workspace.timezone,
    });
    const telegram = useForm({
        telegram_chat: workspace.telegram_chat ?? '',
        telegram_deals_topic: String(workspace.telegram_deals_topic ?? ''),
        telegram_partners_topic: String(workspace.telegram_partners_topic ?? ''),
        telegram_commissions_topic: String(workspace.telegram_commissions_topic ?? ''),
        telegram_team_topic: String(workspace.telegram_team_topic ?? ''),
        telegram_automations_topic: String(workspace.telegram_automations_topic ?? ''),
    });
    const invite = useForm({ email: '', role: 'member' as Role });
    const [copied, setCopied] = useState(false);

    const grantable = roles.filter((role) => tenant.role === 'owner' || role !== 'owner');

    return (
        <>
            <Head title="Workspace" />
            <PageHeader eyebrow={tenant.name} title="Settings">
                <SettingsTabs current="workspace" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                <nav
                    aria-label="Workspace sections"
                    className="flex gap-1.5 overflow-x-auto pb-1 [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
                >
                    {[
                        { href: '#ws-general', label: 'General' },
                        { href: '#ws-alerts', label: 'Alerts & channels' },
                        ...(canManage
                            ? [
                                  { href: '#ws-sales', label: 'Brand & sales' },
                                  { href: '#ws-ai', label: 'AI & privacy' },
                              ]
                            : []),
                        { href: '#ws-team', label: `Team (${members.length})` },
                    ].map((section) => (
                        <a
                            key={section.href}
                            href={section.href}
                            className="shrink-0 rounded-full border bg-card px-3 py-1 text-xs font-medium text-muted-foreground transition-colors hover:border-ring/40 hover:text-foreground"
                        >
                            {section.label}
                        </a>
                    ))}
                </nav>
                <div id="ws-general" className="scroll-mt-20 space-y-4">
                    <Panel title="Workspace">
                        <form
                            className="grid gap-4 sm:grid-cols-[1fr_16rem_auto] sm:items-start"
                            onSubmit={(event) => {
                                event.preventDefault();
                                general.transform((data) => ({
                                    ...telegram.data,
                                    telegram_chat: telegram.data.telegram_chat || null,
                                    ...data,
                                }));
                                general.put('/settings/workspace', { preserveScroll: true });
                            }}
                        >
                            <Field label="Name" error={general.errors.name}>
                                <Input
                                    placeholder="Workspace name"
                                    disabled={!canManage}
                                    value={general.data.name}
                                    onChange={(event) => general.setData('name', event.target.value)}
                                />
                            </Field>
                            <Field
                                label="Timezone"
                                error={general.errors.timezone}
                                hint="Due dates and month boundaries use it"
                            >
                                <Input
                                    placeholder="Africa/Nairobi"
                                    disabled={!canManage}
                                    className="figure"
                                    value={general.data.timezone}
                                    onChange={(event) => general.setData('timezone', event.target.value)}
                                />
                            </Field>
                            {canManage && (
                                <FieldAction>
                                    <Button
                                        type="submit"
                                        tone="primary"
                                        icon={<Check />}
                                        loading={general.processing}
                                        disabled={!general.isDirty}
                                    >
                                        Save
                                    </Button>
                                </FieldAction>
                            )}
                        </form>
                        <p className="mt-3 text-xs text-muted-foreground">
                            Currency{' '}
                            <span className="figure text-foreground">
                                {workspace.currency} ({currencySymbol(workspace.currency)})
                            </span>
                            {tenant.partners && (
                                <>
                                    . Partner portal at{' '}
                                    <span className="figure text-foreground">/p/{workspace.slug}</span>
                                </>
                            )}
                            .
                        </p>
                    </Panel>
                    <Features
                        modules={modules}
                        modulePlans={module_plans}
                        planSpec={plan_spec}
                        features={tenant.features}
                        canManage={canManage}
                    />
                </div>

                <div id="ws-alerts" className="scroll-mt-20 space-y-4">
                    <Panel
                        title="Telegram alerts"
                        note="New deals, deals won and lost, accepted quotes and new members"
                    >
                        <form
                            className="grid gap-4 sm:grid-cols-[1fr_auto] sm:items-start"
                            onSubmit={(event) => {
                                event.preventDefault();
                                telegram.transform((data) => ({
                                    name: workspace.name,
                                    timezone: workspace.timezone,
                                    ...data,
                                    telegram_chat: data.telegram_chat || null,
                                }));
                                telegram.put('/settings/workspace', { preserveScroll: true });
                            }}
                        >
                            <Field
                                label="Chat ID"
                                error={telegram.errors.telegram_chat}
                                hint="A group: add the Noria CRM bot to it and paste the group's ID, which starts with a minus sign, or its @username if public. A person: send the bot /start and paste their numeric ID."
                            >
                                <Input
                                    placeholder="123456789, -1001234567890 or @channel"
                                    disabled={!canManage}
                                    className="figure"
                                    value={telegram.data.telegram_chat}
                                    onChange={(event) => telegram.setData('telegram_chat', event.target.value)}
                                />
                            </Field>
                            {canManage && (
                                <FieldAction>
                                    <Button
                                        type="submit"
                                        tone="primary"
                                        icon={<Check />}
                                        loading={telegram.processing}
                                        disabled={!telegram.isDirty}
                                    >
                                        Save
                                    </Button>
                                    <Button
                                        icon={<Send />}
                                        disabled={!workspace.telegram_chat || telegram.isDirty}
                                        onClick={() => router.post('/telegram-test', {}, { preserveScroll: true })}
                                    >
                                        Send test
                                    </Button>
                                </FieldAction>
                            )}
                            {/^\s*[-@]/.test(telegram.data.telegram_chat) && (
                                <div className="grid gap-3 sm:col-span-2 sm:grid-cols-2 lg:grid-cols-3">
                                    <p className="text-sm text-muted-foreground sm:col-span-2 lg:col-span-3">
                                        If the group uses topics, send each kind of alert to its own one: in Telegram,
                                        copy the link of any message in the topic and paste it here. Leave a field empty
                                        to post in General.
                                    </p>
                                    {topicFields
                                        .filter(
                                            ([field]) =>
                                                tenant.partners ||
                                                (field !== 'telegram_partners_topic' &&
                                                    field !== 'telegram_commissions_topic'),
                                        )
                                        .map(([field, label]) => (
                                            <Field key={field} label={label} error={telegram.errors[field]}>
                                                <Input
                                                    placeholder="Topic link or number"
                                                    disabled={!canManage}
                                                    className="figure"
                                                    value={telegram.data[field]}
                                                    onChange={(event) => telegram.setData(field, event.target.value)}
                                                />
                                            </Field>
                                        ))}
                                </div>
                            )}
                        </form>
                    </Panel>

                    <TextAlerts workspace={workspace} whatsappReady={messaging.whatsapp_ready} canManage={canManage} />
                    {canManage && <Messaging messaging={messaging} connections={channel_connections} />}
                </div>

                {canManage && (
                    <div id="ws-sales" className="scroll-mt-20 space-y-4">
                        <BrandPanel brand={brand} />
                        <QuoteDefaults workspace={workspace} />
                        <ExchangeRates workspace={workspace} rates={rates} currencies={currencies} />
                    </div>
                )}
                {canManage && (
                    <div id="ws-ai" className="scroll-mt-20 space-y-4">
                        <Assistant ai={ai} />
                        <Privacy privacy={privacy} />
                    </div>
                )}

                <div id="ws-team" className="scroll-mt-20 space-y-4">
                    <Panel
                        title="Team"
                        note={
                            seat_limit > 0
                                ? `${members.length} of ${seat_limit} seats used`
                                : `${members.length} members`
                        }
                        actions={
                            seat_limit > 0 && members.length >= seat_limit ? (
                                <Link
                                    href="/settings/billing"
                                    className="text-xs font-medium text-primary hover:underline"
                                >
                                    Add seats or upgrade
                                </Link>
                            ) : undefined
                        }
                        flush
                    >
                        <Table stack>
                            <thead>
                                <tr>
                                    <Th>Member</Th>
                                    <Th>Role</Th>
                                    <Th>Joined</Th>
                                    <ActionsTh />
                                </tr>
                            </thead>
                            <tbody>
                                {members.map((member) => {
                                    const isMe = member.user_id === tenant.user_id;
                                    const editable =
                                        canManage && !isMe && (tenant.role === 'owner' || member.role !== 'owner');

                                    return (
                                        <tr key={member.id}>
                                            <Td>
                                                <span className="flex items-center gap-3">
                                                    <Avatar
                                                        user={{
                                                            id: member.user_id,
                                                            name: member.name,
                                                            avatar: member.avatar,
                                                        }}
                                                    />
                                                    <span className="min-w-0">
                                                        <span className="font-medium">{member.name}</span>
                                                        {isMe && (
                                                            <span className="ml-2 text-xs text-muted-foreground">
                                                                you
                                                            </span>
                                                        )}
                                                        <span className="figure block text-xs text-muted-foreground">
                                                            {member.email}
                                                            {member.phone && <> - {member.phone}</>}
                                                        </span>
                                                    </span>
                                                </span>
                                            </Td>
                                            <Td>
                                                {editable ? (
                                                    <div className="w-32">
                                                        <Select
                                                            value={member.role}
                                                            onChange={(event) =>
                                                                router.put(
                                                                    `/members/${member.id}`,
                                                                    { role: event.target.value },
                                                                    { preserveScroll: true },
                                                                )
                                                            }
                                                        >
                                                            {grantable.map((role) => (
                                                                <option key={role} value={role}>
                                                                    {role[0]?.toUpperCase() + role.slice(1)}
                                                                </option>
                                                            ))}
                                                        </Select>
                                                    </div>
                                                ) : (
                                                    <Badge tone={member.role === 'owner' ? 'primary' : 'neutral'}>
                                                        {member.role}
                                                    </Badge>
                                                )}
                                            </Td>
                                            <Td className="figure text-xs text-muted-foreground">
                                                {date(member.joined_at, tenant.timezone)}
                                            </Td>
                                            <ActionsTd>
                                                <RowActions
                                                    label={`Actions for ${member.name}`}
                                                    actions={[
                                                        {
                                                            label: 'Email',
                                                            icon: Mail,
                                                            href: `mailto:${member.email}`,
                                                            external: true,
                                                        },
                                                        ...phoneActions(member.phone),
                                                        tenant.role === 'owner' &&
                                                            !isMe && {
                                                                label: 'Hand the workspace over',
                                                                icon: Crown,
                                                                onSelect: () =>
                                                                    router.post(
                                                                        `/members/${member.id}/ownership`,
                                                                        {},
                                                                        { preserveScroll: true },
                                                                    ),
                                                                confirm: {
                                                                    title: `Hand ${tenant.name} to ${member.name}?`,
                                                                    description:
                                                                        'They become an owner and you step down to admin.',
                                                                    confirmLabel: 'Hand over',
                                                                },
                                                            },
                                                        (editable || isMe) && {
                                                            label: isMe ? 'Leave workspace' : 'Remove from workspace',
                                                            icon: isMe ? LogOut : UserMinus,
                                                            destructive: true,
                                                            onSelect: () =>
                                                                router.delete(`/members/${member.id}`, {
                                                                    preserveScroll: true,
                                                                }),
                                                            confirm: {
                                                                title: isMe
                                                                    ? `Leave ${tenant.name}?`
                                                                    : `Remove ${member.name}?`,
                                                                description: isMe
                                                                    ? 'Your deals pass to an owner, and you lose access until invited again.'
                                                                    : 'Their deals pass to you. They keep their account and can be invited again.',
                                                                confirmLabel: isMe ? 'Leave' : 'Remove',
                                                            },
                                                        },
                                                    ]}
                                                />
                                            </ActionsTd>
                                        </tr>
                                    );
                                })}
                            </tbody>
                        </Table>
                        {(errors.member || errors.role) && (
                            <p className="px-4 py-2 text-xs text-destructive">{errors.member ?? errors.role}</p>
                        )}
                    </Panel>

                    {canManage && (
                        <Panel title="Invite someone">
                            <form
                                className="grid gap-4 sm:grid-cols-[1fr_10rem_auto] sm:items-start"
                                onSubmit={(event) => {
                                    event.preventDefault();
                                    invite.post('/invitations', {
                                        preserveScroll: true,
                                        onSuccess: () => invite.reset('email'),
                                    });
                                }}
                            >
                                <Field label="Email" error={invite.errors.email}>
                                    <Input
                                        placeholder="colleague@company.co.ke"
                                        type="email"
                                        value={invite.data.email}
                                        onChange={(event) => invite.setData('email', event.target.value)}
                                    />
                                </Field>
                                <Field label="Role" error={invite.errors.role}>
                                    <Select
                                        value={invite.data.role}
                                        onChange={(event) => invite.setData('role', event.target.value as Role)}
                                    >
                                        {grantable.map((role) => (
                                            <option key={role} value={role}>
                                                {role[0]?.toUpperCase() + role.slice(1)}
                                            </option>
                                        ))}
                                    </Select>
                                </Field>
                                <FieldAction>
                                    <Button type="submit" tone="primary" icon={<Send />} loading={invite.processing}>
                                        Invite
                                    </Button>
                                </FieldAction>
                            </form>
                            {typeof invitationUrl === 'string' && (
                                <div className="mt-4 flex items-center gap-2 rounded-md border border-primary/30 bg-primary/5 p-3">
                                    <code className="figure min-w-0 flex-1 truncate text-xs">{invitationUrl}</code>
                                    <Button
                                        size="sm"
                                        icon={<Copy />}
                                        onClick={() => {
                                            void navigator.clipboard.writeText(invitationUrl);
                                            setCopied(true);
                                        }}
                                    >
                                        {copied ? 'Copied' : 'Copy link'}
                                    </Button>
                                </div>
                            )}
                            <p className="mt-3 text-xs text-muted-foreground">
                                Send the link however you like. It works once, for that email address, for 14 days.
                            </p>
                        </Panel>
                    )}

                    {invitations.length > 0 && (
                        <Panel title="Pending invitations" flush>
                            <ul>
                                {invitations.map((invitation) => (
                                    <li
                                        key={invitation.id}
                                        className="flex items-center gap-3 border-b border-rule px-4 py-2.5 last:border-0"
                                    >
                                        <div className="min-w-0 flex-1">
                                            <p className="figure truncate text-sm">{invitation.email}</p>
                                            <p className="text-xs text-muted-foreground">
                                                {invitation.role}, invited {ago(invitation.created_at)}
                                                {invitation.inviter && ` by ${invitation.inviter.name}`}, expires{' '}
                                                {date(invitation.expires_at)}
                                            </p>
                                        </div>
                                        {canManage && (
                                            <RowActions
                                                label={`Actions for ${invitation.email}`}
                                                actions={[
                                                    {
                                                        label: 'Send a new link',
                                                        icon: Send,
                                                        onSelect: () =>
                                                            router.post(
                                                                '/invitations',
                                                                { email: invitation.email, role: invitation.role },
                                                                { preserveScroll: true },
                                                            ),
                                                        confirm: {
                                                            title: `Send ${invitation.email} a new link?`,
                                                            description:
                                                                'The link they have stops working, and the new one lasts 14 days.',
                                                            confirmLabel: 'Send',
                                                        },
                                                    },
                                                    {
                                                        label: 'Copy email',
                                                        icon: Copy,
                                                        onSelect: () =>
                                                            navigator.clipboard?.writeText(invitation.email),
                                                    },
                                                    {
                                                        label: 'Revoke',
                                                        icon: X,
                                                        destructive: true,
                                                        onSelect: () =>
                                                            router.delete(`/invitations/${invitation.id}`, {
                                                                preserveScroll: true,
                                                            }),
                                                        confirm: {
                                                            title: `Revoke the invitation to ${invitation.email}?`,
                                                            description: 'Their link stops working.',
                                                            confirmLabel: 'Revoke',
                                                        },
                                                    },
                                                ]}
                                            />
                                        )}
                                    </li>
                                ))}
                            </ul>
                        </Panel>
                    )}
                    {tenant.role === 'owner' && <DeleteWorkspace name={tenant.name} />}
                </div>
            </div>
        </>
    );
}

function toggleModuleSelection(modules: ModuleDefinition[], current: Set<string>, key: string, checked: boolean) {
    const next = new Set(current);
    const byKey = new Map(modules.map((mod) => [mod.key, mod]));
    const enable = (k: string) => {
        const mod = byKey.get(k);
        if (!mod || next.has(k)) return;
        next.add(k);
        for (const req of mod.requires ?? []) {
            enable(req);
        }
    };
    const disable = (k: string) => {
        if (!next.has(k)) return;
        next.delete(k);
        for (const mod of modules) {
            if ((mod.requires ?? []).includes(k)) {
                disable(mod.key);
            }
        }
    };
    if (checked) enable(key);
    else disable(key);
    return next;
}

function groupModules(modules: ModuleDefinition[]) {
    const groups: Array<{ title: string; items: ModuleDefinition[] }> = [];
    for (const mod of modules) {
        let group = groups.find((entry) => entry.title === mod.group);
        if (!group) {
            group = { title: mod.group, items: [] };
            groups.push(group);
        }
        group.items.push(mod);
    }
    return groups;
}

function Features({
    modules,
    modulePlans,
    planSpec,
    features,
    canManage,
}: {
    modules: ModuleDefinition[];
    modulePlans: Record<string, Plan>;
    planSpec: PlanSpec;
    features: WorkspaceFeatures;
    canManage: boolean;
}) {
    const allowedKeys = useMemo(() => new Set(planSpec.modules), [planSpec.modules]);
    const baseline = useMemo(
        () =>
            new Set(
                modules.filter((mod) => allowedKeys.has(mod.key) && Boolean(features[mod.key])).map((mod) => mod.key),
            ),
        [modules, allowedKeys, features],
    );
    const [selected, setSelected] = useState<Set<string>>(() => new Set(baseline));
    const [filter, setFilter] = useState('');
    const [saving, setSaving] = useState(false);

    useEffect(() => {
        setSelected(new Set(baseline));
    }, [baseline]);

    const dirty = useMemo(() => {
        if (selected.size !== baseline.size) return true;
        for (const key of selected) {
            if (!baseline.has(key)) return true;
        }
        return false;
    }, [selected, baseline]);

    const labelsByKey = useMemo(() => new Map(modules.map((mod) => [mod.key, mod.label])), [modules]);
    const filtered = useMemo(() => {
        const needle = filter.trim().toLowerCase();
        if (!needle) return modules;
        return modules.filter(
            (mod) =>
                mod.label.toLowerCase().includes(needle) ||
                mod.description.toLowerCase().includes(needle) ||
                mod.group.toLowerCase().includes(needle),
        );
    }, [modules, filter]);
    const groups = useMemo(() => groupModules(filtered), [filtered]);

    const save = () => {
        setSaving(true);
        router.put(
            '/features',
            { enabled: Array.from(selected) },
            {
                preserveScroll: true,
                onFinish: () => setSaving(false),
            },
        );
    };

    return (
        <Panel title="Modules" note="Choose only what this workspace uses; turning a module off deletes nothing">
            <div className="space-y-5">
                <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border bg-muted/30 p-3">
                    <div className="flex flex-wrap items-center gap-3">
                        <p className="figure text-sm font-medium">
                            {selected.size} of {modules.length} modules enabled
                        </p>
                        <div className="w-48">
                            <Input
                                aria-label="Search modules"
                                placeholder="Search modules..."
                                value={filter}
                                onChange={(event) => setFilter(event.target.value)}
                            />
                        </div>
                    </div>
                    {canManage && (
                        <div className="flex flex-wrap gap-2">
                            <Button
                                size="sm"
                                tone="secondary"
                                onClick={() =>
                                    setSelected(
                                        new Set(
                                            modules.filter((mod) => allowedKeys.has(mod.key)).map((mod) => mod.key),
                                        ),
                                    )
                                }
                            >
                                Enable all
                            </Button>
                            <Button size="sm" tone="secondary" onClick={() => setSelected(new Set())}>
                                Core only
                            </Button>
                        </div>
                    )}
                </div>

                {groups.length === 0 ? (
                    <p className="text-sm text-muted-foreground">No modules match your search.</p>
                ) : (
                    groups.map((group) => (
                        <div key={group.title} className="space-y-2.5">
                            <p className="eyebrow">{group.title}</p>
                            <div className="grid gap-3 sm:grid-cols-2">
                                {group.items.map((mod) => {
                                    const allowed = allowedKeys.has(mod.key);
                                    const requiredPlan = modulePlans[mod.key];
                                    const reqs = (mod.requires ?? [])
                                        .map((key) => labelsByKey.get(key) ?? key)
                                        .join(', ');
                                    return (
                                        <label
                                            key={mod.key}
                                            className={`flex items-start gap-3 rounded-md border bg-card p-3 text-sm ${!allowed ? 'opacity-70' : ''}`}
                                        >
                                            <input
                                                type="checkbox"
                                                className="mt-0.5"
                                                checked={allowed && selected.has(mod.key)}
                                                disabled={!canManage || !allowed}
                                                onChange={(event) =>
                                                    setSelected((current) =>
                                                        toggleModuleSelection(
                                                            modules,
                                                            current,
                                                            mod.key,
                                                            event.target.checked,
                                                        ),
                                                    )
                                                }
                                            />
                                            <span>
                                                <span className="flex flex-wrap items-center gap-2 font-medium">
                                                    <span>{mod.label}</span>
                                                    {!allowed && requiredPlan && (
                                                        <Link
                                                            href="/settings/billing"
                                                            className="rounded border px-1.5 py-0.5 text-[10px] font-medium capitalize text-primary hover:underline"
                                                        >
                                                            {requiredPlan}+
                                                        </Link>
                                                    )}
                                                </span>
                                                <span className="block text-xs text-muted-foreground">
                                                    {mod.description}
                                                </span>
                                                {reqs && (
                                                    <span className="mt-1 block text-[11px] text-muted-foreground">
                                                        Requires {reqs}
                                                    </span>
                                                )}
                                            </span>
                                        </label>
                                    );
                                })}
                            </div>
                        </div>
                    ))
                )}

                {canManage && (
                    <div className="flex flex-wrap items-center justify-end gap-2 border-t pt-3">
                        <Button
                            size="sm"
                            tone="ghost"
                            disabled={!dirty || saving}
                            onClick={() => setSelected(new Set(baseline))}
                        >
                            Reset
                        </Button>
                        <Button
                            size="sm"
                            tone="primary"
                            icon={<Check />}
                            loading={saving}
                            disabled={!dirty}
                            onClick={save}
                        >
                            Save modules
                        </Button>
                    </div>
                )}
            </div>
        </Panel>
    );
}

function TextAlerts({
    workspace,
    whatsappReady,
    canManage,
}: {
    workspace: Workspace;
    whatsappReady: boolean;
    canManage: boolean;
}) {
    const toggle = (channel: 'sms' | 'whatsapp', on: boolean) =>
        router.put('/text-alerts', { [channel]: on }, { preserveScroll: true });

    return (
        <Panel title="Text alerts" note="Off unless turned on here; each person then picks theirs under Your account">
            <div className="space-y-3">
                <label className="flex items-start gap-3 text-sm">
                    <input
                        type="checkbox"
                        className="mt-0.5"
                        checked={!!workspace.sms_alerts}
                        disabled={!canManage}
                        onChange={(event) => toggle('sms', event.target.checked)}
                    />
                    <span>
                        <span className="font-medium">SMS</span>
                        <span className="block text-xs text-muted-foreground">
                            Members with a phone on their account can get notifications by SMS through the configured
                            provider.
                        </span>
                    </span>
                </label>
                <label className="flex items-start gap-3 text-sm">
                    <input
                        type="checkbox"
                        className="mt-0.5"
                        checked={!!workspace.whatsapp_alerts}
                        disabled={!canManage || (!whatsappReady && !workspace.whatsapp_alerts)}
                        onChange={(event) => toggle('whatsapp', event.target.checked)}
                    />
                    <span>
                        <span className="font-medium">WhatsApp</span>
                        <span className="block text-xs text-muted-foreground">
                            {whatsappReady
                                ? 'Sent with the approved alert template, so it reaches people who have not written in.'
                                : 'Needs an approved WhatsApp template, set as REACH_WHATSAPP_ALERT_TEMPLATE, before it can be turned on.'}
                        </span>
                    </span>
                </label>
            </div>
        </Panel>
    );
}

function DeleteWorkspace({ name }: { name: string }) {
    const form = useForm({ confirm: '' });

    return (
        <Panel
            title="Delete workspace"
            note="Owners only. Nobody can open it once asked, and it is erased 30 days later"
        >
            <form
                className="grid gap-4 sm:grid-cols-[1fr_auto] sm:items-start"
                onSubmit={(event) => {
                    event.preventDefault();
                    form.delete('/workspace');
                }}
            >
                <Field
                    label={`Type ${name} to confirm`}
                    error={form.errors.confirm}
                    hint="Deals, contacts, messages, files and history go with it. Any owner can keep it during the 30 days."
                >
                    <Input
                        placeholder={name}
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
                        disabled={form.data.confirm.trim() !== name}
                    >
                        Delete
                    </Button>
                </FieldAction>
            </form>
        </Panel>
    );
}

function BrandPanel({ brand }: { brand: WorkspaceBrand }) {
    const [color, setColor] = useState(brand.color ?? '#1d4ed8');
    const [custom, setCustom] = useState(brand.color !== null);
    const [logo, setLogo] = useState<File | null>(null);
    const [preview, setPreview] = useState<string | null>(brand.logo);
    const [errors, setErrors] = useState<Record<string, string>>({});
    const [busy, setBusy] = useState(false);
    const shown: WorkspaceBrand = { name: brand.name, color: custom ? color : null, logo: preview };
    const save = (data: Record<string, string | boolean | File>) =>
        router.post('/settings/brand', data, {
            forceFormData: true,
            preserveScroll: true,
            onStart: () => setBusy(true),
            onFinish: () => setBusy(false),
            onError: setErrors,
            onSuccess: () => {
                setErrors({});
                setLogo(null);
            },
        });

    return (
        <Panel title="Brand" note="Your web forms, quotes and partner portal wear it">
            <div className="grid gap-5 sm:grid-cols-[1fr_16rem]">
                <form
                    className="space-y-4"
                    onSubmit={(event) => {
                        event.preventDefault();
                        save({ brand_color: custom ? color : '', ...(logo ? { logo } : {}) });
                    }}
                >
                    <Field
                        label="Logo"
                        error={errors.logo}
                        hint="PNG, JPG or WebP up to 1 MB. A wide logo on a clear background works best."
                    >
                        <div className="flex flex-wrap items-center gap-2">
                            <span className="inline-flex h-9 cursor-pointer items-center gap-1.5 rounded-md border px-3 text-sm hover:bg-accent">
                                <Upload className="size-3.5" /> {preview ? 'Replace' : 'Upload'}
                                <input
                                    type="file"
                                    accept=".png,.jpg,.jpeg,.webp"
                                    className="sr-only"
                                    onChange={(event) => {
                                        const file = event.target.files?.[0] ?? null;
                                        setLogo(file);
                                        if (file) setPreview(URL.createObjectURL(file));
                                    }}
                                />
                            </span>
                            {brand.logo && !logo && (
                                <Button
                                    size="sm"
                                    tone="ghost"
                                    icon={<Trash2 />}
                                    onClick={() => save({ brand_color: brand.color ?? '', remove_logo: true })}
                                >
                                    Remove
                                </Button>
                            )}
                        </div>
                    </Field>
                    <Field label="Brand color" error={errors.brand_color}>
                        <div className="flex flex-wrap items-center gap-2">
                            <input
                                type="color"
                                aria-label="Pick a brand color"
                                value={/^#[0-9a-f]{6}$/i.test(color) ? color : '#1d4ed8'}
                                onChange={(event) => {
                                    setColor(event.target.value);
                                    setCustom(true);
                                }}
                                className="h-9 w-12 cursor-pointer rounded-md border bg-card p-1"
                            />
                            <div className="w-28">
                                <Input
                                    dense
                                    className="figure"
                                    placeholder="#1d4ed8"
                                    value={custom ? color : ''}
                                    onChange={(event) => {
                                        setColor(event.target.value);
                                        setCustom(event.target.value !== '');
                                    }}
                                />
                            </div>
                            {custom && (
                                <Button size="sm" tone="ghost" onClick={() => setCustom(false)}>
                                    Use Noria blue
                                </Button>
                            )}
                        </div>
                    </Field>
                    <Button type="submit" tone="primary" icon={<Check />} loading={busy}>
                        Save
                    </Button>
                </form>
                <div style={brandStyle(shown)} className="relative overflow-hidden rounded-xl border bg-background p-4">
                    <div className="absolute -top-16 -left-16 size-48 rounded-full bg-[color-mix(in_oklab,var(--brand)_22%,transparent)] blur-2xl" />
                    <div className="relative space-y-3">
                        <WorkspaceMark brand={shown} className="h-9 min-w-9" />
                        <p className="font-display text-base leading-tight font-semibold">Let's talk</p>
                        <div className="h-7 rounded-md border bg-card" />
                        <div className="flex h-8 items-center justify-center rounded-md bg-[var(--brand)] text-xs font-semibold text-[var(--brand-ink)]">
                            Send message
                        </div>
                    </div>
                </div>
            </div>
        </Panel>
    );
}

function ExchangeRates({
    workspace,
    rates,
    currencies,
}: {
    workspace: Workspace;
    rates: Rate[];
    currencies: string[];
}) {
    const tenant = useTenant();
    const canMultiCurrency = tenant.capabilities.multi_currency;
    const open = currencies.filter(
        (code) => code !== workspace.currency && !rates.some((rate) => rate.currency === code),
    );
    const form = useForm({ currency: open[0] ?? '', rate: '' });

    return (
        <Panel
            title="Currencies"
            note={`Deals in other currencies total in ${workspace.currency} at these rates`}
            actions={
                !canMultiCurrency ? (
                    <Link href="/settings/billing" className="text-xs font-medium text-primary hover:underline">
                        Growth+ plan
                    </Link>
                ) : undefined
            }
        >
            <div className="space-y-3">
                {rates.length > 0 && (
                    <ul className="divide-y rounded-md border">
                        {rates.map((rate) => (
                            <RateRow key={rate.currency} rate={rate} base={workspace.currency} />
                        ))}
                    </ul>
                )}
                {open.length > 0 ? (
                    <form
                        className="grid gap-3 sm:grid-cols-[8rem_1fr_auto] sm:items-start"
                        onSubmit={(event) => {
                            event.preventDefault();
                            form.put('/exchange-rates', { preserveScroll: true, onSuccess: () => form.reset('rate') });
                        }}
                    >
                        <Field label="Currency" error={form.errors.currency}>
                            <Select
                                value={form.data.currency}
                                onChange={(event) => form.setData('currency', event.target.value)}
                            >
                                {open.map((code) => (
                                    <option key={code} value={code}>
                                        {code}
                                    </option>
                                ))}
                            </Select>
                        </Field>
                        <Field label={`1 ${form.data.currency} in ${workspace.currency}`} error={form.errors.rate}>
                            <Input
                                inputMode="decimal"
                                className="figure"
                                placeholder="129.50"
                                value={form.data.rate}
                                onChange={(event) => form.setData('rate', event.target.value)}
                            />
                        </Field>
                        <FieldAction>
                            <Button
                                type="submit"
                                icon={<Plus />}
                                loading={form.processing}
                                disabled={!form.data.rate.trim()}
                            >
                                Add
                            </Button>
                        </FieldAction>
                    </form>
                ) : (
                    <p className="text-xs text-muted-foreground">Every supported currency has a rate.</p>
                )}
            </div>
        </Panel>
    );
}

function RateRow({ rate, base }: { rate: Rate; base: string }) {
    const form = useForm({ currency: rate.currency, rate: rate.rate });

    return (
        <li className="flex flex-wrap items-center gap-3 px-3 py-2 text-sm">
            <span className="figure">1 {rate.currency} =</span>
            <form
                className="flex flex-1 items-center gap-2"
                onSubmit={(event) => {
                    event.preventDefault();
                    form.put('/exchange-rates', { preserveScroll: true });
                }}
            >
                <Input
                    inputMode="decimal"
                    className="figure max-w-40"
                    placeholder="129.50"
                    aria-label={`${rate.currency} rate`}
                    value={form.data.rate}
                    onChange={(event) => form.setData('rate', event.target.value)}
                />
                <span className="text-muted-foreground">{base}</span>
                <Button type="submit" size="sm" icon={<Check />} loading={form.processing} disabled={!form.isDirty}>
                    Save
                </Button>
            </form>
            <span className="text-xs text-muted-foreground">{rate.deals === 1 ? '1 deal' : `${rate.deals} deals`}</span>
            {rate.deals === 0 && (
                <Button
                    size="sm"
                    tone="ghost"
                    icon={<X />}
                    aria-label={`Remove ${rate.currency}`}
                    onClick={() => router.delete(`/exchange-rates/${rate.currency}`, { preserveScroll: true })}
                />
            )}
            {form.errors.rate && <p className="w-full text-xs text-destructive">{form.errors.rate}</p>}
        </li>
    );
}

function QuoteDefaults({ workspace }: { workspace: Workspace }) {
    const tenant = useTenant();
    const canApprove = tenant.capabilities.quote_approvals;
    const form = useForm({
        tax_percent: String((workspace.tax_bps ?? 0) / 100),
        quote_terms: workspace.quote_terms ?? '',
        quote_approval_percent: workspace.quote_approval_bps === null ? '' : String(workspace.quote_approval_bps / 100),
    });

    return (
        <Panel title="Quotes" note="Defaults for new quotes">
            <form
                className="grid gap-4 sm:grid-cols-[10rem_10rem_1fr_auto] sm:items-start"
                onSubmit={(event) => {
                    event.preventDefault();
                    form.transform((data) => ({
                        name: workspace.name,
                        timezone: workspace.timezone,
                        telegram_chat: workspace.telegram_chat,
                        tax_percent: data.tax_percent || '0',
                        quote_terms: data.quote_terms || null,
                        quote_approval_percent: data.quote_approval_percent.trim() || null,
                    }));
                    form.put('/settings/workspace', { preserveScroll: true });
                }}
            >
                <Field label="Tax %" error={form.errors.tax_percent}>
                    <Input
                        placeholder="16"
                        inputMode="decimal"
                        value={form.data.tax_percent}
                        onChange={(event) => form.setData('tax_percent', event.target.value)}
                    />
                </Field>
                <Field
                    label="Approval above %"
                    error={form.errors.quote_approval_percent}
                    hint={canApprove ? 'Blank for no limit' : 'Growth+ plan required'}
                >
                    <Input
                        placeholder="15"
                        inputMode="decimal"
                        disabled={!canApprove}
                        value={form.data.quote_approval_percent}
                        onChange={(event) => form.setData('quote_approval_percent', event.target.value)}
                    />
                </Field>
                <Field label="Terms" error={form.errors.quote_terms}>
                    <Textarea
                        placeholder="Payment due within 30 days"
                        rows={3}
                        value={form.data.quote_terms}
                        onChange={(event) => form.setData('quote_terms', event.target.value)}
                    />
                </Field>
                <FieldAction>
                    <Button
                        type="submit"
                        tone="primary"
                        icon={<Check />}
                        loading={form.processing}
                        disabled={!form.isDirty}
                    >
                        Save
                    </Button>
                </FieldAction>
            </form>
        </Panel>
    );
}

type NativeChannel = 'sms' | 'whatsapp';

interface NativeConnection {
    hook: string;
    connected: boolean;
    enabled: boolean;
    sender: string;
    business_account_id: string;
}

function NativeMessaging({ channel, connection }: { channel: NativeChannel; connection: NativeConnection }) {
    const sms = channel === 'sms';
    const form = useForm({
        enabled: connection.connected ? connection.enabled : true,
        sender: connection.sender,
        api_key: '',
        client_id: '',
        access_key: '',
        webhook_secret: '',
        token: '',
        app_secret: '',
        verify_token: '',
        business_account_id: connection.business_account_id,
    });
    const fields = sms
        ? ([
              ['api_key', 'API key'],
              ['client_id', 'Client ID'],
              ['access_key', 'Access key'],
              ['webhook_secret', 'Delivery webhook secret'],
          ] as const)
        : ([
              ['token', 'Access token'],
              ['app_secret', 'App secret'],
              ['verify_token', 'Webhook verify token'],
          ] as const);
    return (
        <form
            className="space-y-3 text-sm"
            onSubmit={(event) => {
                event.preventDefault();
                form.put(`/messaging/${channel}`, {
                    preserveScroll: true,
                    onSuccess: () =>
                        form.reset(
                            'api_key',
                            'client_id',
                            'access_key',
                            'webhook_secret',
                            'token',
                            'app_secret',
                            'verify_token',
                        ),
                });
            }}
        >
            <div className="flex items-center justify-between gap-3">
                <h3 className="font-medium">{sms ? 'Noria SMS' : 'Meta WhatsApp'}</h3>
                <Badge>
                    {connection.connected ? (connection.enabled ? 'Configured' : 'Disabled') : 'Not configured'}
                </Badge>
            </div>
            <Field label={sms ? 'Approved sender ID' : 'Phone number ID'} error={form.errors.sender}>
                <Input
                    placeholder={sms ? 'Sender ID' : 'Phone number ID'}
                    value={form.data.sender}
                    onChange={(event) => form.setData('sender', event.target.value)}
                />
            </Field>
            {!sms && (
                <Field
                    label="Business account ID"
                    error={form.errors.business_account_id}
                    hint="Required to list approved templates."
                >
                    <Input
                        placeholder="Business account ID"
                        value={form.data.business_account_id}
                        onChange={(event) => form.setData('business_account_id', event.target.value)}
                    />
                </Field>
            )}
            <div className="grid gap-2 sm:grid-cols-2">
                {fields.map(([key, label]) => (
                    <Field key={key} label={label} error={form.errors[key]}>
                        <Input
                            type="password"
                            autoComplete="new-password"
                            placeholder={connection.connected ? 'Leave blank to keep' : ''}
                            value={form.data[key]}
                            onChange={(event) => form.setData(key, event.target.value)}
                        />
                    </Field>
                ))}
            </div>
            <Field
                label="Webhook address"
                hint={
                    sms
                        ? 'Configure this as the Noria SMS delivery callback. Append ?token= followed by your delivery webhook secret if Noria SMS cannot send the secret header.'
                        : 'Subscribe this Meta callback to messages.'
                }
            >
                <div className="flex gap-2">
                    <Input readOnly placeholder="Webhook address" className="figure text-xs" value={connection.hook} />
                    <Button icon={<Copy />} onClick={() => navigator.clipboard?.writeText(connection.hook)}>
                        Copy
                    </Button>
                </div>
            </Field>
            <div className="flex items-center justify-between gap-3">
                <label className="flex items-center gap-2">
                    <input
                        type="checkbox"
                        checked={form.data.enabled}
                        onChange={(event) => form.setData('enabled', event.target.checked)}
                    />
                    Enable this channel
                </label>
                <Button type="submit" tone="primary" loading={form.processing}>
                    Save
                </Button>
            </div>
        </form>
    );
}

function WhatsAppHealth({ connectionId }: { connectionId: string }) {
    const [checking, setChecking] = useState(false);
    const [result, setResult] = useState<{
        meta_verified: boolean;
        error?: string;
        sender?: { quality_rating: string };
        templates?: { name: string; language: string; status: string }[];
        more_templates?: boolean;
        template_error?: string;
        template_events?: {
            template_name: string;
            template_language: string;
            kind: string;
            value: string;
            reason: string | null;
            reported_at: string;
        }[];
        activity?: {
            last_inbound_at: string | null;
            last_outbound_at: string | null;
            last_delivered_message_at: string | null;
        };
    }>();

    const check = async () => {
        setChecking(true);
        try {
            const response = await fetch(`/messaging/connections/${connectionId}/health`, {
                headers: { Accept: 'application/json', ...workspaceHeader() },
            });
            if (!response.ok) throw new Error('Could not check this sender.');
            setResult(await response.json());
        } catch {
            setResult({ meta_verified: false, error: 'Could not check this sender.' });
        } finally {
            setChecking(false);
        }
    };

    return (
        <div className="space-y-1">
            <Button size="sm" loading={checking} onClick={() => void check()}>
                Check sender
            </Button>
            {result && (
                <div className="text-xs text-muted-foreground" role="status">
                    <p>
                        {result.meta_verified
                            ? `Verified with Meta${result.sender?.quality_rating ? ` · ${result.sender.quality_rating}` : ''}`
                            : result.error}
                    </p>
                    {result.activity && (
                        <p>
                            Inbound:{' '}
                            {result.activity.last_inbound_at ? ago(result.activity.last_inbound_at) : 'None observed'}
                            {' · '}Sent:{' '}
                            {result.activity.last_outbound_at ? ago(result.activity.last_outbound_at) : 'None observed'}
                            {' · '}Delivered:{' '}
                            {result.activity.last_delivered_message_at
                                ? ago(result.activity.last_delivered_message_at)
                                : 'None observed'}
                        </p>
                    )}
                    {result.template_error && <p>{result.template_error}</p>}
                    {result.templates && (
                        <details>
                            <summary>
                                Meta templates ({result.templates.length}
                                {result.more_templates ? '+' : ''})
                            </summary>
                            <ul>
                                {result.templates.map((template) => (
                                    <li key={`${template.name}:${template.language}`}>
                                        {template.name} ({template.language}): {template.status.toLowerCase()}
                                    </li>
                                ))}
                            </ul>
                        </details>
                    )}
                    {!!result.template_events?.length && (
                        <details>
                            <summary>Template updates from Meta</summary>
                            <ul>
                                {result.template_events.map((event, index) => (
                                    <li key={`${event.template_name}:${event.kind}:${event.reported_at}:${index}`}>
                                        {event.template_name} ({event.template_language}): {event.kind}{' '}
                                        {event.value.toLowerCase()}
                                        {event.reason && ` - ${event.reason}`} · {ago(event.reported_at)}
                                    </li>
                                ))}
                            </ul>
                        </details>
                    )}
                </div>
            )}
        </div>
    );
}

interface WhatsAppCampaignSummary {
    id: string;
    name: string;
    template_name: string;
    template_language: string;
    template_body: string;
    status: string;
    excluded: number;
}

interface WhatsAppCampaignList {
    page: number;
    more: boolean;
    campaigns: WhatsAppCampaignSummary[];
    counts: { campaign_id: string; status: string; count: number }[];
    tags: { id: string; name: string }[];
    views: { id: string; name: string }[];
}

const whatsappCampaignURL = '/messaging/whatsapp/campaigns';

function WhatsAppCampaigns({ senders }: { senders: ChannelConnectionItem[] }) {
    const [data, setData] = useState<WhatsAppCampaignList>();
    const [busy, setBusy] = useState(false);
    const [error, setError] = useState('');
    const [preview, setPreview] = useState<{ reachable: number; skipped: Record<string, number>; sample: string }>();
    const [draft, setDraft] = useState({
        name: '',
        connection_id: '',
        template: '',
        language: '',
        tag_id: '',
        view_id: '',
        parameters: '',
    });

    const load = async (page = data?.page ?? 1) => {
        const response = await fetch(`${whatsappCampaignURL}?page=${page}`, {
            headers: { Accept: 'application/json', ...workspaceHeader() },
        });
        if (!response.ok) throw new Error('Could not load WhatsApp campaigns.');
        setData(await response.json());
    };
    const act = async (work: () => Promise<void>) => {
        setBusy(true);
        setError('');
        try {
            await work();
        } catch (err) {
            setError(err instanceof Error ? err.message : 'Campaign update failed.');
        } finally {
            setBusy(false);
        }
    };
    const decide = (campaign: WhatsAppCampaignSummary, action: string) => {
        confirmFirst(
            {
                title: `${action[0]?.toUpperCase() ?? ''}${action.slice(1)} ${campaign.name}?`,
                description:
                    action === 'cancel'
                        ? 'Recipients not yet submitted will not be sent this campaign.'
                        : 'This sends the displayed Meta template to eligible recipients in the saved audience during workspace business hours.',
                confirmLabel: `${action[0]?.toUpperCase() ?? ''}${action.slice(1)} campaign`,
            },
            () =>
                void act(async () => {
                    await postJSON(`${whatsappCampaignURL}/${campaign.id}`, { action, confirm: true }, 'PUT');
                    await load();
                }),
        );
    };

    return (
        <div className="mt-5 space-y-3 border-t border-rule pt-3 text-sm">
            <div className="flex items-center justify-between gap-3">
                <h3 className="font-medium">WhatsApp campaigns</h3>
                <Button size="sm" loading={busy} onClick={() => void act(load)}>
                    {data ? 'Refresh' : 'Open campaigns'}
                </Button>
            </div>
            {error && (
                <p role="alert" className="text-danger">
                    {error}
                </p>
            )}
            {data && (
                <>
                    <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
                        <Field label="Campaign name">
                            <Input
                                placeholder="Name"
                                value={draft.name}
                                maxLength={128}
                                onChange={(event) => setDraft({ ...draft, name: event.target.value })}
                            />
                        </Field>
                        <Field label="Sender">
                            <Select
                                value={draft.connection_id}
                                onChange={(event) => setDraft({ ...draft, connection_id: event.target.value })}
                            >
                                <option value="">Select a sender</option>
                                {senders.map((sender) => (
                                    <option key={sender.id} value={sender.id}>
                                        {sender.name || sender.sender}
                                    </option>
                                ))}
                            </Select>
                        </Field>
                        <Field label="Audience">
                            <Select
                                value={
                                    draft.tag_id ? `tag:${draft.tag_id}` : draft.view_id ? `view:${draft.view_id}` : ''
                                }
                                onChange={(event) => {
                                    const [kind, id = ''] = event.target.value.split(':');
                                    setDraft({
                                        ...draft,
                                        tag_id: kind === 'tag' ? id : '',
                                        view_id: kind === 'view' ? id : '',
                                    });
                                }}
                            >
                                <option value="">All opted-in contacts</option>
                                {data.tags.map((tag) => (
                                    <option key={tag.id} value={`tag:${tag.id}`}>
                                        Tag: {tag.name}
                                    </option>
                                ))}
                                {data.views.map((view) => (
                                    <option key={view.id} value={`view:${view.id}`}>
                                        Saved view: {view.name}
                                    </option>
                                ))}
                            </Select>
                        </Field>
                        <Field label="Approved Meta template">
                            <Input
                                placeholder="template_name"
                                value={draft.template}
                                onChange={(event) => setDraft({ ...draft, template: event.target.value })}
                            />
                        </Field>
                        <Field label="Template language">
                            <Input
                                placeholder="en_US"
                                value={draft.language}
                                onChange={(event) => setDraft({ ...draft, language: event.target.value })}
                            />
                        </Field>
                        <Field
                            label="Template variables"
                            hint="One value per numbered variable. Use {{first_name}}, {{last_name}}, {{full_name}}, {{company}}, or {{workspace}}. Add a fallback like {{company|your team}}."
                        >
                            <Textarea
                                placeholder="{{first_name}}"
                                value={draft.parameters}
                                rows={2}
                                onChange={(event) => setDraft({ ...draft, parameters: event.target.value })}
                            />
                        </Field>
                    </div>
                    <Button
                        size="sm"
                        disabled={
                            busy ||
                            !draft.name.trim() ||
                            !draft.connection_id ||
                            !draft.template.trim() ||
                            !draft.language.trim()
                        }
                        onClick={() =>
                            void act(async () => {
                                const result = await postJSON<{
                                    reachable: number;
                                    skipped: Record<string, number>;
                                    sample: string;
                                }>(whatsappCampaignURL, {
                                    ...draft,
                                    tag_id: draft.tag_id || null,
                                    view_id: draft.view_id || null,
                                    parameters:
                                        draft.parameters.trim() === '' ? [] : draft.parameters.trim().split('\n'),
                                });
                                setPreview(result);
                                await load(1);
                            })
                        }
                    >
                        Save audience preview
                    </Button>
                    {preview && (
                        <div role="status">
                            <p>
                                {preview.reachable} reachable · {preview.skipped.no_current_consent ?? 0} without
                                current consent · {preview.skipped.invalid_phone ?? 0} invalid phone ·{' '}
                                {preview.skipped.duplicate_phone ?? 0} duplicate phone ·{' '}
                                {preview.skipped.missing_variables ?? 0} missing variables
                            </p>
                            <p>Example: {preview.sample}</p>
                        </div>
                    )}
                    {data.campaigns.map((campaign) => {
                        const counts = data.counts.filter((count) => count.campaign_id === campaign.id);
                        return (
                            <div key={campaign.id} className="space-y-2 rounded-md border border-rule p-3">
                                <p className="font-medium">
                                    {campaign.name} · {campaign.status}
                                </p>
                                <p className="text-muted-foreground">
                                    {campaign.template_name} ({campaign.template_language}): {campaign.template_body}
                                </p>
                                <p>
                                    {counts
                                        .map((count) => `${count.count} ${count.status.replaceAll('_', ' ')}`)
                                        .join(' · ')}{' '}
                                    · {campaign.excluded} excluded
                                </p>
                                <div className="flex flex-wrap gap-2">
                                    {campaign.status === 'draft' &&
                                        counts.some((count) => count.status === 'pending') && (
                                            <Button
                                                size="sm"
                                                disabled={busy}
                                                onClick={() => decide(campaign, 'launch')}
                                            >
                                                Confirm and launch
                                            </Button>
                                        )}
                                    {campaign.status === 'paused' &&
                                        counts.some((count) => count.status === 'pending') && (
                                            <Button
                                                size="sm"
                                                disabled={busy}
                                                onClick={() => decide(campaign, 'resume')}
                                            >
                                                Resume pending
                                            </Button>
                                        )}
                                    {['complete', 'paused'].includes(campaign.status) &&
                                        counts.some((count) => count.status === 'failed') && (
                                            <Button size="sm" disabled={busy} onClick={() => decide(campaign, 'retry')}>
                                                Retry rejected
                                            </Button>
                                        )}
                                    {['draft', 'running', 'paused'].includes(campaign.status) && (
                                        <Button
                                            size="sm"
                                            tone="ghost"
                                            disabled={busy}
                                            onClick={() => decide(campaign, 'cancel')}
                                        >
                                            Cancel
                                        </Button>
                                    )}
                                </div>
                            </div>
                        );
                    })}
                    {(data.page > 1 || data.more) && (
                        <nav aria-label="Campaign pages" className="flex items-center justify-between gap-3">
                            <Button
                                size="sm"
                                disabled={busy || data.page === 1}
                                onClick={() => void act(() => load(data.page - 1))}
                            >
                                Newer campaigns
                            </Button>
                            <span>Page {data.page}</span>
                            <Button
                                size="sm"
                                disabled={busy || !data.more}
                                onClick={() => void act(() => load(data.page + 1))}
                            >
                                Older campaigns
                            </Button>
                        </nav>
                    )}
                </>
            )}
        </div>
    );
}

function Messaging({
    messaging,
    connections,
}: {
    messaging: Props['messaging'];
    connections: ChannelConnectionItem[];
}) {
    const tenant = useTenant();
    const form = useForm({ reach_signing_secret: '' });
    const [adding, setAdding] = useState(false);
    const addForm = useForm({
        channel: 'email' as ChannelConnectionItem['channel'],
        provider: 'ses',
        name: '',
        sender: '',
        domain: '',
        region: 'af-south-1',
        mode: 'managed',
        is_default: true,
        enabled: true,
    });

    const providerOptions: Record<ChannelConnectionItem['channel'], string[]> = {
        email: ['ses', 'reach'],
        sms: ['noriasms', 'africas_talking', 'twilio', 'reach'],
        whatsapp: ['whatsapp_cloud', 'reach'],
        telegram: ['telegram', 'reach'],
    };

    return (
        <Panel
            title="Messaging channels"
            actions={
                <Button size="sm" icon={<Plus />} onClick={() => setAdding((open) => !open)}>
                    {adding ? 'Close' : 'Add channel'}
                </Button>
            }
        >
            {adding && (
                <form
                    className="mb-5 space-y-3 rounded-md border border-rule bg-muted/30 p-3 text-sm"
                    onSubmit={(event) => {
                        event.preventDefault();
                        addForm.post('/messaging/connections', {
                            preserveScroll: true,
                            onSuccess: () => {
                                addForm.reset('name', 'sender', 'domain');
                                setAdding(false);
                            },
                        });
                    }}
                >
                    <div className="grid gap-2 sm:grid-cols-3">
                        <Field label="Channel" error={addForm.errors.channel}>
                            <Select
                                value={addForm.data.channel}
                                onChange={(event) => {
                                    const next = event.target.value as ChannelConnectionItem['channel'];
                                    addForm.setData({
                                        ...addForm.data,
                                        channel: next,
                                        provider: providerOptions[next][0],
                                    });
                                }}
                            >
                                <option value="email">Email</option>
                                <option value="sms">SMS</option>
                                <option value="whatsapp">WhatsApp</option>
                                <option value="telegram">Telegram</option>
                            </Select>
                        </Field>
                        <Field label="Provider" error={addForm.errors.provider}>
                            <Select
                                value={addForm.data.provider}
                                onChange={(event) => addForm.setData('provider', event.target.value)}
                            >
                                {providerOptions[addForm.data.channel].map((provider) => (
                                    <option key={provider} value={provider}>
                                        {provider}
                                    </option>
                                ))}
                            </Select>
                        </Field>
                        <Field label="Label" error={addForm.errors.name}>
                            <Input
                                placeholder="e.g. Sales email"
                                value={addForm.data.name}
                                onChange={(event) => addForm.setData('name', event.target.value)}
                            />
                        </Field>
                    </div>
                    <div className="grid gap-2 sm:grid-cols-2">
                        <Field label="Sender" error={addForm.errors.sender}>
                            <Input
                                placeholder={
                                    addForm.data.channel === 'email'
                                        ? 'sales@company.com'
                                        : addForm.data.channel === 'sms'
                                          ? 'SENDERID'
                                          : 'Phone number ID or handle'
                                }
                                value={addForm.data.sender}
                                onChange={(event) => addForm.setData('sender', event.target.value)}
                            />
                        </Field>
                        {addForm.data.channel === 'email' && (
                            <Field label="Domain (optional)" error={addForm.errors.domain}>
                                <Input
                                    placeholder="company.com"
                                    value={addForm.data.domain}
                                    onChange={(event) => addForm.setData('domain', event.target.value)}
                                />
                            </Field>
                        )}
                    </div>
                    <div className="flex items-center justify-between gap-3">
                        <label className="flex items-center gap-2">
                            <input
                                type="checkbox"
                                checked={addForm.data.is_default}
                                onChange={(event) => addForm.setData('is_default', event.target.checked)}
                            />
                            Default for this channel
                        </label>
                        <Button type="submit" tone="primary" size="sm" loading={addForm.processing}>
                            Save channel
                        </Button>
                    </div>
                </form>
            )}
            {connections.length > 0 && (
                <ul className="mb-5 divide-y divide-rule rounded-md border border-rule text-sm">
                    {connections.map((item) => (
                        <li key={item.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-2.5">
                            <div className="min-w-0">
                                <div className="flex flex-wrap items-center gap-2">
                                    <span className="font-medium">{item.name || item.sender}</span>
                                    <Badge tone="neutral">
                                        {item.channel} / {item.provider}
                                    </Badge>
                                    {item.is_default && <Badge tone="success">Default</Badge>}
                                    {!item.enabled && <Badge tone="warning">Disabled</Badge>}
                                </div>
                                <p className="figure text-xs text-muted-foreground">{item.sender}</p>
                            </div>
                            <div className="flex items-center gap-1.5">
                                {item.provider === 'whatsapp_cloud' && item.enabled && (
                                    <WhatsAppHealth connectionId={item.id} />
                                )}
                                {!item.is_default && (
                                    <Button
                                        size="sm"
                                        tone="ghost"
                                        onClick={() =>
                                            router.put(
                                                `/messaging/connections/${item.id}`,
                                                {
                                                    channel: item.channel,
                                                    provider: item.provider,
                                                    name: item.name,
                                                    sender: item.sender,
                                                    enabled: item.enabled,
                                                    is_default: true,
                                                },
                                                { preserveScroll: true },
                                            )
                                        }
                                    >
                                        Set default
                                    </Button>
                                )}
                                <Button
                                    size="sm"
                                    tone="ghost"
                                    onClick={() =>
                                        router.delete(`/messaging/connections/${item.id}`, { preserveScroll: true })
                                    }
                                >
                                    Remove
                                </Button>
                            </div>
                        </li>
                    ))}
                </ul>
            )}
            <div className="grid gap-5 lg:grid-cols-2">
                <NativeMessaging channel="sms" connection={messaging.native.sms} />
                <NativeMessaging channel="whatsapp" connection={messaging.native.whatsapp} />
            </div>
            {tenant.features.whatsapp &&
                connections.some(
                    (item) => item.channel === 'whatsapp' && item.provider === 'whatsapp_cloud' && item.enabled,
                ) && (
                    <WhatsAppCampaigns
                        senders={connections.filter(
                            (item) => item.channel === 'whatsapp' && item.provider === 'whatsapp_cloud' && item.enabled,
                        )}
                    />
                )}
            <details className="mt-5 space-y-3 border-t border-rule pt-3 text-sm">
                <summary className="cursor-pointer font-medium">Reach fallback</summary>
                <p className="text-muted-foreground">
                    For existing Reach senders, add a webhook for{' '}
                    <code className="figure text-foreground">message.received</code> and the delivery events pointing at
                    this address, then paste its signing secret here.
                </p>
                <div className="flex gap-2">
                    <Input
                        placeholder="Webhook address"
                        readOnly
                        value={messaging.reach_hook}
                        className="figure text-xs"
                    />
                    <Button icon={<Copy />} onClick={() => navigator.clipboard?.writeText(messaging.reach_hook)}>
                        Copy
                    </Button>
                </div>
                <form
                    className="flex items-end gap-2"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.put('/messaging', { preserveScroll: true, onSuccess: () => form.reset() });
                    }}
                >
                    <Field
                        label="Reach signing secret"
                        error={form.errors.reach_signing_secret}
                        hint={
                            messaging.has_reach_secret
                                ? 'A secret is saved. Enter a new one to replace it.'
                                : 'Not set: incoming messages are refused.'
                        }
                        className="flex-1"
                    >
                        <Input
                            type="password"
                            placeholder="whsec_..."
                            value={form.data.reach_signing_secret}
                            onChange={(event) => form.setData('reach_signing_secret', event.target.value)}
                        />
                    </Field>
                    <FieldAction>
                        <Button
                            type="submit"
                            tone="primary"
                            icon={<Check />}
                            loading={form.processing}
                            disabled={!form.data.reach_signing_secret}
                        >
                            Save
                        </Button>
                    </FieldAction>
                </form>
            </details>
        </Panel>
    );
}

function Assistant({ ai }: { ai: Props['ai'] }) {
    const chosen = ai.models.find((option) => option.id === ai.model) ?? ai.models[0];
    const priceOf = (id: string) => ai.models.find((option) => option.id === id);
    const total = ai.usage.reduce((sum, row) => sum + row.input_tokens + row.output_tokens, 0);
    const spend = ai.usage.reduce((sum, row) => {
        const price = priceOf(row.model);
        return price?.priced
            ? sum + (row.input_tokens * price.input_price + row.output_tokens * price.output_price) / 1e6
            : sum;
    }, 0);

    return (
        <Panel title="AI assistant" note="Summaries, drafts, notes, enrichment, triage and Ask">
            <div className="space-y-3 text-sm">
                <Providers ai={ai} />
                {!ai.configured && (
                    <p className="text-muted-foreground">
                        {providerNames[ai.provider]} has no API key on this server yet. Add this workspace's own key
                        below, or pick another provider.
                    </p>
                )}
                <label className="flex items-start gap-2">
                    <input
                        type="checkbox"
                        className="mt-1"
                        disabled={!ai.configured}
                        checked={ai.enabled}
                        onChange={(event) =>
                            router.put('/ai', { enabled: event.target.checked }, { preserveScroll: true })
                        }
                    />
                    <span>
                        Turn on AI features for this workspace
                        <span className="block text-xs text-muted-foreground">
                            {ai.provider === 'openrouter'
                                ? "When on, the record, its activity and its messages are sent through OpenRouter to the model below, only to providers that don't keep or train on the data."
                                : `When on, the record, its activity and its messages are sent to ${providerNames[ai.provider]} for the model below, under ${providerNames[ai.provider]}'s API data terms.`}{' '}
                            Nothing is sent while this is off.
                        </span>
                    </span>
                </label>
                <ModelChoice
                    label="Model for writing and reasoning"
                    note="Ask, drafts, summaries, notes and deal assessments"
                    field="model"
                    value={ai.model}
                    ai={ai}
                />
                <ModelChoice
                    label="Model for quick work"
                    note="Sorting incoming messages and reading websites"
                    field="quick_model"
                    value={ai.quick_model}
                    ai={ai}
                />
                <p className="text-xs text-muted-foreground">
                    Cheapest first. Prices are per million tokens at list price. If {chosen?.name ?? 'a model'} is down,{' '}
                    {ai.provider === 'openrouter'
                        ? 'the next cheapest models from two other providers answer instead.'
                        : `the next cheapest ${providerNames[ai.provider]} models answer instead.`}{' '}
                    Search by meaning uses OpenRouter when a key is available; without one, records are still found by
                    their words.
                </p>
                <Autonomy
                    field="applies_changes"
                    checked={ai.applies_changes}
                    disabled={!ai.configured}
                    label="Let the assistant make changes without asking"
                    note="Creating and updating deals, contacts, companies and tasks, moving stages and logging to the timeline. Each change is recorded on the record's timeline as made by the assistant, and can be undone."
                />
                <Autonomy
                    field="sends_messages"
                    checked={ai.sends_messages}
                    disabled={!ai.configured}
                    label="Let the assistant send messages and quotes without asking"
                    note="Email, WhatsApp, SMS and quotes reach your customers and cannot be taken back. Leave this off to confirm each one."
                />
                <Budget ai={ai} disabled={!ai.configured} />
                <p className="text-xs text-muted-foreground">
                    Agents that brief people each morning, tidy the data and run your own instructions are set up in{' '}
                    <Link href="/settings/agents" className="text-primary hover:underline">
                        Agents
                    </Link>
                    .
                </p>
                {ai.usage.length > 0 && (
                    <table className="w-full text-xs">
                        <thead>
                            <tr className="text-left text-muted-foreground">
                                <th className="py-1 font-medium">This month</th>
                                <th className="py-1 font-medium">Model</th>
                                <th className="py-1 text-right font-medium">Requests</th>
                                <th className="py-1 text-right font-medium">Tokens</th>
                            </tr>
                        </thead>
                        <tbody>
                            {ai.usage.map((row) => (
                                <tr key={row.feature + row.model} className="border-t border-rule">
                                    <td className="py-1 capitalize">{row.feature}</td>
                                    <td className="py-1 text-muted-foreground">
                                        {priceOf(row.model)?.name ?? row.model}
                                    </td>
                                    <td className="figure py-1 text-right">{row.calls}</td>
                                    <td className="figure py-1 text-right">
                                        {(row.input_tokens + row.output_tokens).toLocaleString()}
                                    </td>
                                </tr>
                            ))}
                            <tr className="border-t font-medium">
                                <td className="py-1">Total</td>
                                <td className="py-1 font-normal text-muted-foreground">
                                    {spend > 0 && `about ${currencySymbol('USD')}${spend.toFixed(2)} at today's prices`}
                                </td>
                                <td />
                                <td className="figure py-1 text-right">{total.toLocaleString()}</td>
                            </tr>
                        </tbody>
                    </table>
                )}
            </div>
        </Panel>
    );
}

function Providers({ ai }: { ai: Props['ai'] }) {
    return (
        <div className="space-y-3">
            <Field
                label="Provider"
                hint="OpenRouter reaches every listed model with one key. Anthropic and OpenAI connect directly."
            >
                <Select
                    value={ai.provider}
                    onChange={(event) => router.put('/ai', { provider: event.target.value }, { preserveScroll: true })}
                >
                    {ai.providers.map((choice) => (
                        <option key={choice.id} value={choice.id}>
                            {providerNames[choice.id]}
                            {choice.own_key ? ' - own key' : choice.server ? ' - server key' : ' - needs a key'}
                        </option>
                    ))}
                </Select>
            </Field>
            {ai.providers.map((choice) => (
                <ProviderKey key={choice.id} choice={choice} />
            ))}
        </div>
    );
}

function ProviderKey({ choice }: { choice: Props['ai']['providers'][number] }) {
    const field = `${choice.id}_key`;
    const form = useForm({ [field]: '' });
    const name = providerNames[choice.id];
    return (
        <form
            onSubmit={(event) => {
                event.preventDefault();
                form.put('/ai', { preserveScroll: true, onSuccess: () => form.reset() });
            }}
        >
            <Field
                label={`This workspace's ${name} key`}
                error={form.errors[field]}
                hint={
                    choice.own_key
                        ? `Saved. Usage is billed to this workspace's ${name} account.`
                        : choice.server
                          ? `Optional. Without it, the server's ${name} key is used.`
                          : `Needed to use ${name}.`
                }
            >
                <div className="flex gap-2">
                    <PasswordInput
                        value={form.data[field]}
                        autoComplete="off"
                        placeholder={choice.own_key ? 'Saved' : `${name} API key`}
                        onChange={(event) => form.setData(field, event.target.value)}
                    />
                    <Button type="submit" loading={form.processing} disabled={!form.data[field]?.trim()}>
                        Save
                    </Button>
                    {choice.own_key && (
                        <ConfirmButton
                            confirmLabel="Remove"
                            description={
                                choice.server
                                    ? `The server's ${name} key is used instead.`
                                    : `${name} stops working for this workspace until a key is added.`
                            }
                            onConfirm={() => router.put('/ai', { [field]: null }, { preserveScroll: true })}
                        >
                            Remove
                        </ConfirmButton>
                    )}
                </div>
            </Field>
        </form>
    );
}

function ModelChoice({
    label,
    note,
    field,
    value,
    ai,
}: {
    label: string;
    note: string;
    field: 'model' | 'quick_model';
    value: string | null;
    ai: Props['ai'];
}) {
    return (
        <Field label={label} hint={note}>
            <Select
                disabled={!ai.configured}
                value={value ?? ''}
                onChange={(event) => router.put('/ai', { [field]: event.target.value }, { preserveScroll: true })}
            >
                <option value="">Cheapest available{ai.models[0] ? ` (${ai.models[0].name})` : ''}</option>
                {ai.models.map((option) => (
                    <option key={option.id} value={option.id}>
                        {providerNames[option.provider] ?? option.provider} {option.name}
                        {option.priced
                            ? ` - ${perMillion(option.input_price)} in, ${perMillion(option.output_price)} out`
                            : ''}
                    </option>
                ))}
            </Select>
        </Field>
    );
}

function Budget({ ai, disabled }: { ai: Props['ai']; disabled: boolean }) {
    const isKES = ai.budget_currency === 'KES';
    const initial =
        ai.budget_minor === null ? '' : isKES ? String(ai.budget_minor) : (ai.budget_minor / 100).toFixed(2);
    const form = useForm({ budget: initial });
    const remaining = Math.max(0, ai.plan_budget_minor - ai.spent_kes);
    const approxReplies = Math.floor(remaining / 0.5);

    return (
        <form
            className="space-y-2"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) => ({ budget: data.budget || null }));
                form.put('/ai', { preserveScroll: true });
            }}
        >
            <div className="rounded-md border bg-muted/30 px-3 py-2 text-xs text-muted-foreground">
                {ai.using_own_key ? (
                    <span>Using your own AI provider key: unlimited usage at Ksh 0 markup.</span>
                ) : ai.plan_budget_minor > 0 ? (
                    <span>
                        Plan allowance:{' '}
                        <strong className="figure text-foreground">Ksh {ai.spent_kes.toFixed(0)}</strong> of{' '}
                        <strong className="figure text-foreground">Ksh {ai.plan_budget_minor.toLocaleString()}</strong>{' '}
                        used this month (~{approxReplies.toLocaleString()} fast replies left)
                        {ai.topup_minor > 0
                            ? `, including Ksh ${ai.topup_minor.toLocaleString()} top-up credit`
                            : ''}.{' '}
                        <Link href="/settings/billing" className="font-medium text-primary hover:underline">
                            Billing
                        </Link>
                    </span>
                ) : (
                    <span>Custom monthly AI budget.</span>
                )}
            </div>
            <div className="flex items-end gap-2">
                <Field
                    label={`Monthly AI budget cap in ${ai.budget_currency}`}
                    error={form.errors.budget}
                    className="w-56"
                >
                    <Input
                        inputMode="decimal"
                        disabled={disabled}
                        value={form.data.budget}
                        placeholder="No extra cap"
                        onChange={(event) => form.setData('budget', event.target.value)}
                    />
                </Field>
                <Button type="submit" disabled={disabled} loading={form.processing}>
                    Save
                </Button>
            </div>
            <p className="text-xs text-muted-foreground">
                Every AI feature stops for the month once spending reaches this or your plan allowance. Leave empty for
                no extra workspace cap.
            </p>
        </form>
    );
}

function Autonomy({
    field,
    checked,
    disabled,
    label,
    note,
}: {
    field: 'applies_changes' | 'sends_messages';
    checked: boolean;
    disabled: boolean;
    label: string;
    note: string;
}) {
    return (
        <label className="flex items-start gap-2">
            <input
                type="checkbox"
                className="mt-1"
                disabled={disabled}
                checked={checked}
                onChange={(event) => router.put('/ai', { [field]: event.target.checked }, { preserveScroll: true })}
            />
            <span>
                {label}
                <span className="block text-xs text-muted-foreground">{note}</span>
            </span>
        </label>
    );
}

function Privacy({ privacy }: { privacy: Props['privacy'] }) {
    const form = useForm({
        message_retention_days: privacy.message_retention_days?.toString() ?? '',
        outreach_needs_consent: privacy.outreach_needs_consent,
    });

    return (
        <Panel title="Privacy" note="Consent, retention and data requests">
            <form
                className="space-y-3 text-sm"
                onSubmit={(event) => {
                    event.preventDefault();
                    form.transform((data) => ({
                        ...data,
                        message_retention_days: data.message_retention_days
                            ? Number(data.message_retention_days)
                            : null,
                    }));
                    form.put('/privacy', { preserveScroll: true });
                }}
            >
                <label className="flex items-start gap-2">
                    <input
                        type="checkbox"
                        className="mt-1"
                        checked={form.data.outreach_needs_consent}
                        onChange={(event) => form.setData('outreach_needs_consent', event.target.checked)}
                    />
                    <span>
                        Automations and sequences only reach people with recorded consent
                        <span className="block text-xs text-muted-foreground">
                            Opt-outs are always respected, including STOP replies. With this on, outreach also skips
                            anyone with no consent on record for that channel.
                        </span>
                    </span>
                </label>
                <Field label="Delete message bodies after (days)" error={form.errors.message_retention_days}>
                    <Input
                        inputMode="numeric"
                        placeholder="Keep forever"
                        className="figure max-w-40"
                        value={form.data.message_retention_days}
                        onChange={(event) =>
                            form.setData('message_retention_days', event.target.value.replace(/\D/g, ''))
                        }
                    />
                </Field>
                <div className="flex justify-end">
                    <Button type="submit" loading={form.processing} disabled={!form.isDirty}>
                        Save
                    </Button>
                </div>
            </form>
            {privacy.requests.length > 0 && (
                <table className="mt-3 w-full text-xs">
                    <thead>
                        <tr className="text-left text-muted-foreground">
                            <th className="py-1 font-medium">Data requests</th>
                            <th className="py-1 font-medium">Handled by</th>
                            <th className="py-1 text-right font-medium">When</th>
                        </tr>
                    </thead>
                    <tbody>
                        {privacy.requests.map((request) => (
                            <tr key={request.id} className="border-t border-rule">
                                <td className="py-1">
                                    {request.kind === 'access' ? 'Export' : 'Erasure'}
                                    {request.note && <span className="text-muted-foreground"> - {request.note}</span>}
                                </td>
                                <td className="py-1">{request.handler?.name}</td>
                                <td className="figure py-1 text-right">{date(request.completed_at)}</td>
                            </tr>
                        ))}
                    </tbody>
                </table>
            )}
        </Panel>
    );
}
