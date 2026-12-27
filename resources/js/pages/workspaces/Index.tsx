import { Head, Link, router, useForm } from '@inertiajs/react';
import { ArrowRight, ChevronDown, ChevronUp, Plus, ShieldCheck, Undo2 } from 'lucide-react';
import { useMemo, useState } from 'react';
import { Badge, Button, ButtonLink, Field, Input, Select } from '@/components/ui';
import { useShared } from '@/layouts';
import { currencyCodes, currencySymbol, date } from '@/lib/format';
import type { ModuleDefinition, Role } from '@/types';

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
    modules: ModuleDefinition[];
}

function toggleModule(modules: ModuleDefinition[], current: string[], key: string, checked: boolean): string[] {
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
    return Array.from(next);
}

export default function Workspaces({ workspaces, modules }: Props) {
    const form = useForm({
        name: '',
        currency: 'KES',
        modules: modules.filter((mod) => mod.default).map((mod) => mod.key),
    });
    const [showModules, setShowModules] = useState(false);
    const { auth } = useShared();
    const labelsByKey = useMemo(() => new Map(modules.map((mod) => [mod.key, mod.label])), [modules]);
    const groups = useMemo(() => {
        const list: Array<{ title: string; items: ModuleDefinition[] }> = [];
        for (const mod of modules) {
            let group = list.find((entry) => entry.title === mod.group);
            if (!group) {
                group = { title: mod.group, items: [] };
                list.push(group);
            }
            group.items.push(mod);
        }
        return list;
    }, [modules]);

    return (
        <>
            <Head title="Workspaces" />
            <div className="space-y-9">
                <div className="space-y-2">
                    <h1 className="font-display text-[2rem] leading-tight font-semibold tracking-tight">Workspaces</h1>
                    <p className="text-[15px] text-muted-foreground">
                        Each workspace keeps its own pipeline, modules and team.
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
                    {modules.length > 0 && (
                        <div className="space-y-3">
                            <button
                                type="button"
                                className="flex w-full items-center justify-between rounded-md border bg-muted/30 px-3 py-2 text-left text-xs font-medium hover:bg-muted/50"
                                onClick={() => setShowModules((open) => !open)}
                            >
                                <span>Choose modules ({form.data.modules.length} selected)</span>
                                {showModules ? <ChevronUp className="size-4" /> : <ChevronDown className="size-4" />}
                            </button>
                            {showModules && (
                                <div className="space-y-4 rounded-md border bg-secondary/15 p-3">
                                    <div className="flex flex-wrap items-center justify-between gap-2">
                                        <p className="text-xs text-muted-foreground">
                                            Pick only what this workspace needs. You can change modules later without
                                            losing data.
                                        </p>
                                        <div className="flex gap-2">
                                            <Button
                                                type="button"
                                                size="sm"
                                                tone="secondary"
                                                onClick={() =>
                                                    form.setData(
                                                        'modules',
                                                        modules.map((mod) => mod.key),
                                                    )
                                                }
                                            >
                                                Enable all
                                            </Button>
                                            <Button
                                                type="button"
                                                size="sm"
                                                tone="secondary"
                                                onClick={() => form.setData('modules', [])}
                                            >
                                                Core only
                                            </Button>
                                        </div>
                                    </div>
                                    {groups.map((group) => (
                                        <div key={group.title} className="space-y-2">
                                            <p className="eyebrow">{group.title}</p>
                                            <div className="grid gap-2 sm:grid-cols-2">
                                                {group.items.map((mod) => {
                                                    const reqs = (mod.requires ?? [])
                                                        .map((key) => labelsByKey.get(key) ?? key)
                                                        .join(', ');
                                                    return (
                                                        <label key={mod.key} className="flex items-start gap-2 text-xs">
                                                            <input
                                                                type="checkbox"
                                                                className="mt-0.5"
                                                                checked={form.data.modules.includes(mod.key)}
                                                                onChange={(event) =>
                                                                    form.setData(
                                                                        'modules',
                                                                        toggleModule(
                                                                            modules,
                                                                            form.data.modules,
                                                                            mod.key,
                                                                            event.target.checked,
                                                                        ),
                                                                    )
                                                                }
                                                            />
                                                            <span>
                                                                <span className="font-medium">{mod.label}</span>
                                                                {reqs && (
                                                                    <span className="block text-[11px] text-muted-foreground">
                                                                        Requires {reqs}
                                                                    </span>
                                                                )}
                                                            </span>
                                                        </label>
                                                    );
                                                })}
                                            </div>
                                        </div>
                                    ))}
                                </div>
                            )}
                            {form.errors.modules && <p className="text-xs text-destructive">{form.errors.modules}</p>}
                        </div>
                    )}
                    <Button type="submit" tone="primary" loading={form.processing} icon={<Plus />}>
                        Create
                    </Button>
                </form>
            </div>
        </>
    );
}
