import { Head, router, useForm, usePage } from '@inertiajs/react';
import { Check, Copy, LogOut, Send, UserMinus, X } from 'lucide-react';
import { useState } from 'react';
import {
    Badge,
    Button,
    ConfirmButton,
    Field,
    FieldAction,
    Input,
    PageHeader,
    Panel,
    Select,
    Table,
    Td,
    Th,
} from '@/components/ui';
import { ago, currencySymbol, date } from '@/lib/format';
import { SettingsTabs, useTenant } from '@/layouts';
import type { Role, Workspace } from '@/types';

interface Member {
    id: string;
    user_id: string;
    name: string;
    email: string;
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

interface Props {
    workspace: Workspace;
    members: Member[];
    invitations: Invitation[];
}

const roles: Role[] = ['owner', 'admin', 'member'];

export default function WorkspaceSettings({ workspace, members, invitations }: Props) {
    const tenant = useTenant();
    const canManage = tenant.role !== 'member';
    const page = usePage();
    const invitationUrl = (page.flash as Record<string, unknown> | undefined)?.invitation_url;
    const errors = page.props.errors as Record<string, string>;

    const general = useForm({
        name: workspace.name,
        timezone: workspace.timezone,
        telegram_chat: workspace.telegram_chat ?? '',
    });
    const invite = useForm({ email: '', role: 'member' as Role });
    const [copied, setCopied] = useState(false);

    const grantable = roles.filter((role) => tenant.role === 'owner' || role !== 'owner');

    return (
        <>
            <Head title="Settings" />
            <PageHeader eyebrow={tenant.name} title="Settings">
                <SettingsTabs current="workspace" />
            </PageHeader>
            <div className="grid max-w-5xl gap-4 p-4 sm:p-6">
                <Panel title="Workspace">
                    <form
                        className="grid gap-4 sm:grid-cols-[1fr_16rem_auto] sm:items-start"
                        onSubmit={(event) => {
                            event.preventDefault();
                            general.put(tenant.path('/settings'), { preserveScroll: true });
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
                        . Address <span className="figure text-foreground">/w/{workspace.slug}</span>.
                    </p>
                </Panel>

                <Panel title="Telegram alerts" note="Deals won and lost, new deals, commission and new members">
                    <form
                        className="grid gap-4 sm:grid-cols-[1fr_auto] sm:items-start"
                        onSubmit={(event) => {
                            event.preventDefault();
                            general.transform((data) => ({ ...data, telegram_chat: data.telegram_chat || null }));
                            general.put(tenant.path('/settings'), { preserveScroll: true });
                        }}
                    >
                        <Field
                            label="Group chat ID"
                            error={general.errors.telegram_chat}
                            hint="Add the Noria CRM bot to your team's Telegram group, then paste the group's chat ID. Group IDs start with -100."
                        >
                            <Input
                                placeholder="-1001234567890"
                                disabled={!canManage}
                                className="figure"
                                value={general.data.telegram_chat}
                                onChange={(event) => general.setData('telegram_chat', event.target.value)}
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
                                <Button
                                    icon={<Send />}
                                    disabled={!workspace.telegram_chat || general.isDirty}
                                    onClick={() =>
                                        router.post(tenant.path('/telegram-test'), {}, { preserveScroll: true })
                                    }
                                >
                                    Send test
                                </Button>
                            </FieldAction>
                        )}
                    </form>
                </Panel>

                <Panel title="Team" note={`${members.length} members`} flush>
                    <Table>
                        <thead>
                            <tr>
                                <Th>Member</Th>
                                <Th>Role</Th>
                                <Th>Joined</Th>
                                <Th />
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
                                            <span className="font-medium">{member.name}</span>
                                            {isMe && <span className="ml-2 text-xs text-muted-foreground">you</span>}
                                            <span className="figure block text-xs text-muted-foreground">
                                                {member.email}
                                            </span>
                                        </Td>
                                        <Td>
                                            {editable ? (
                                                <div className="w-32">
                                                    <Select
                                                        value={member.role}
                                                        onChange={(event) =>
                                                            router.put(
                                                                tenant.path(`/members/${member.id}`),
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
                                        <Td align="right">
                                            {(editable || isMe) && (
                                                <ConfirmButton
                                                    icon={isMe ? <LogOut /> : <UserMinus />}
                                                    onConfirm={() =>
                                                        router.delete(tenant.path(`/members/${member.id}`), {
                                                            preserveScroll: true,
                                                        })
                                                    }
                                                >
                                                    {isMe ? 'Leave' : 'Remove'}
                                                </ConfirmButton>
                                            )}
                                        </Td>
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
                                invite.post(tenant.path('/invitations'), {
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
                                        <ConfirmButton
                                            icon={<X />}
                                            onConfirm={() =>
                                                router.delete(tenant.path(`/invitations/${invitation.id}`), {
                                                    preserveScroll: true,
                                                })
                                            }
                                        >
                                            Revoke
                                        </ConfirmButton>
                                    )}
                                </li>
                            ))}
                        </ul>
                    </Panel>
                )}
            </div>
        </>
    );
}
