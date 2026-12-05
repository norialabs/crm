import { Head, useForm } from '@inertiajs/react';
import { Check, X } from 'lucide-react';
import { Button, Field, Segmented, Select } from '@/components/ui';

interface Request {
    client_id: string;
    redirect_uri: string;
    code_challenge: string;
    state: string;
    scope: string;
    resource: string;
}

interface Props {
    problem?: string;
    client?: { name: string; host: string };
    request?: Request;
    workspaces?: Array<{ id: string; name: string }>;
    current?: string;
    write?: boolean;
}

export default function Authorize({ problem, client, request, workspaces = [], current, write }: Props) {
    const form = useForm({
        client_id: request?.client_id ?? '',
        redirect_uri: request?.redirect_uri ?? '',
        code_challenge: request?.code_challenge ?? '',
        state: request?.state ?? '',
        scope: request?.scope ?? '',
        resource: request?.resource ?? '',
        workspace_id: workspaces.some((workspace) => workspace.id === current) ? current : (workspaces[0]?.id ?? ''),
        ability: write ? 'write' : 'read',
        allow: true,
    });
    const answer = (allow: boolean) => {
        form.transform((data) => ({ ...data, allow }));
        form.post('/oauth/authorize');
    };

    if (problem || !client) {
        return (
            <>
                <Head title="Connect an app" />
                <div className="space-y-3">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Can't connect
                    </h1>
                    <p className="text-[15px] text-muted-foreground">{problem}</p>
                </div>
            </>
        );
    }

    return (
        <>
            <Head title={`Connect ${client.name}`} />
            <form
                className="space-y-7"
                onSubmit={(event) => {
                    event.preventDefault();
                    answer(true);
                }}
            >
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">
                        Connect {client.name}
                    </h1>
                    <p className="text-[15px] text-muted-foreground">
                        {client.name} will work in Noria CRM as you, seeing only what you can see. It returns to{' '}
                        <span className="font-medium text-foreground">{client.host}</span>.
                    </p>
                </div>
                {workspaces.length === 0 ? (
                    <p className="text-sm text-destructive">You are not in a workspace yet.</p>
                ) : (
                    <Field label="Workspace" error={form.errors.workspace_id}>
                        <Select
                            value={form.data.workspace_id}
                            onChange={(event) => form.setData('workspace_id', event.target.value)}
                        >
                            {workspaces.map((workspace) => (
                                <option key={workspace.id} value={workspace.id}>
                                    {workspace.name}
                                </option>
                            ))}
                        </Select>
                    </Field>
                )}
                <Field label="It can" error={form.errors.ability}>
                    {write ? (
                        <Segmented
                            value={form.data.ability}
                            onChange={(ability) => form.setData('ability', ability)}
                            options={[
                                { value: 'read', label: 'Read only' },
                                { value: 'write', label: 'Read and change' },
                            ]}
                        />
                    ) : (
                        <p className="text-sm">Read only, as the app asked.</p>
                    )}
                </Field>
                <p className="text-xs text-muted-foreground">
                    You can disconnect it any time under Settings, Access and integrations.
                </p>
                <div className="flex gap-2">
                    <Button
                        type="submit"
                        tone="primary"
                        icon={<Check />}
                        loading={form.processing}
                        disabled={workspaces.length === 0}
                    >
                        Allow
                    </Button>
                    <Button tone="ghost" icon={<X />} onClick={() => answer(false)}>
                        Deny
                    </Button>
                </div>
            </form>
        </>
    );
}
