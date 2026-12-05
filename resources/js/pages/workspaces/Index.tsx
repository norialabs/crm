import { Head, Link, router, useForm } from '@inertiajs/react';
import { ArrowRight, Plus, ShieldCheck, Undo2 } from 'lucide-react';
import { Badge, Button, ButtonLink, Field, Input, Select } from '@/components/ui';
import { useShared } from '@/layouts';
import { currencyCodes, currencySymbol, date } from '@/lib/format';
import type { Role } from '@/types';

interface Props {
    workspaces: Array<{
        id: string;
        slug: string;
        name: string;
        currency: string;
        role: Role;
        purge_on: string | null;
        suspended: boolean;
    }>;
}

export default function Workspaces({ workspaces }: Props) {
    const form = useForm({ name: '', currency: 'KES' });
    const { auth } = useShared();

    return (
        <>
            <Head title="Workspaces" />
            <div className="space-y-9">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">Workspaces</h1>
                    <p className="text-[15px] text-muted-foreground">
                        Each workspace keeps its own pipeline, partners and team.
                    </p>
                    {auth.user?.platform_role && (
                        <ButtonLink href="/platform/workspaces" size="sm" icon={<ShieldCheck />}>
                            Platform
                        </ButtonLink>
                    )}
                </div>
                {workspaces.length > 0 && (
                    <ul className="divide-y rounded-lg border bg-card">
                        {workspaces.map((workspace) =>
                            workspace.suspended && !workspace.purge_on ? (
                                <li key={workspace.slug} className="flex items-center justify-between gap-3 px-4 py-3">
                                    <span>
                                        <span className="block text-sm font-medium text-muted-foreground">
                                            {workspace.name}
                                        </span>
                                        <span className="text-xs text-muted-foreground">
                                            Suspended. Contact Noria Technologies to restore it.
                                        </span>
                                    </span>
                                    <Badge tone="warning">Suspended</Badge>
                                </li>
                            ) : workspace.purge_on ? (
                                <li key={workspace.slug} className="flex items-center justify-between gap-3 px-4 py-3">
                                    <span>
                                        <span className="block text-sm font-medium text-muted-foreground line-through">
                                            {workspace.name}
                                        </span>
                                        <span className="text-xs text-destructive">
                                            Deleted on {date(workspace.purge_on)}
                                        </span>
                                    </span>
                                    <Button
                                        size="sm"
                                        icon={<Undo2 />}
                                        onClick={() => router.post(`/workspaces/${workspace.id}/keeping`)}
                                    >
                                        Keep
                                    </Button>
                                </li>
                            ) : (
                                <li key={workspace.slug}>
                                    <Link
                                        href={`/workspaces/${workspace.id}/switch`}
                                        method="post"
                                        as="button"
                                        className="flex w-full items-center justify-between gap-3 px-4 py-3 text-left hover:bg-accent"
                                    >
                                        <span>
                                            <span className="block text-sm font-medium">{workspace.name}</span>
                                            <span className="text-xs text-muted-foreground capitalize">
                                                {workspace.role} - {workspace.currency}
                                            </span>
                                        </span>
                                        <ArrowRight className="size-4 text-muted-foreground" />
                                    </Link>
                                </li>
                            ),
                        )}
                    </ul>
                )}
                <form
                    className="space-y-4 rounded-lg border bg-card p-4"
                    onSubmit={(event) => {
                        event.preventDefault();
                        form.post('/workspaces');
                    }}
                >
                    <h2 className="text-sm font-semibold">New workspace</h2>
                    <div className="grid grid-cols-[1fr_6rem] gap-3">
                        <Field label="Name" error={form.errors.name}>
                            <Input
                                placeholder="Company or team name"
                                value={form.data.name}
                                onChange={(event) => form.setData('name', event.target.value)}
                            />
                        </Field>
                        <Field label="Currency" error={form.errors.currency}>
                            <Select
                                value={form.data.currency}
                                onChange={(event) => form.setData('currency', event.target.value)}
                            >
                                {currencyCodes().map((code) => (
                                    <option key={code} value={code}>
                                        {code} ({currencySymbol(code)})
                                    </option>
                                ))}
                            </Select>
                        </Field>
                    </div>
                    <Button type="submit" tone="primary" loading={form.processing} icon={<Plus />}>
                        Create
                    </Button>
                </form>
            </div>
        </>
    );
}
