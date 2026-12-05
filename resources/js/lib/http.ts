import { router } from '@inertiajs/react';

let pageWorkspace: string | undefined;

export function followWorkspace(id: string | undefined) {
    pageWorkspace = id;
}

export function workspaceHeader(): Record<string, string> {
    return pageWorkspace ? { 'X-Workspace': pageWorkspace } : {};
}

export function xsrfToken(): string {
    const match = document.cookie.match(/(?:^|;\s*)XSRF-TOKEN=([^;]+)/);
    return match ? decodeURIComponent(match[1] ?? '') : '';
}

export class RequestError extends Error {
    constructor(
        message: string,
        public status: number,
        public errors: Record<string, string[]> = {},
    ) {
        super(message);
    }
}

export async function postJSON<T>(url: string, body: unknown = {}, method = 'POST'): Promise<T> {
    const response = await fetch(url, {
        method,
        credentials: 'same-origin',
        headers: {
            Accept: 'application/json',
            'Content-Type': 'application/json',
            'X-Requested-With': 'XMLHttpRequest',
            'X-XSRF-TOKEN': xsrfToken(),
            ...workspaceHeader(),
        },
        body: JSON.stringify(body),
    });
    const text = await response.text();
    const data = text ? JSON.parse(text) : {};

    if (!response.ok) {
        const errors = (data.errors ?? {}) as Record<string, string[]>;
        const first = Object.values(errors)[0]?.[0];
        throw new RequestError(first ?? data.message ?? 'Something went wrong.', response.status, errors);
    }

    return data as T;
}

export interface Confirmation {
    title: string;
    description?: string;
    confirmLabel?: string;
    destructive?: boolean;
}

const confirmEvent = 'noria:confirm';
let approved = false;
let submitting = false;

export function confirmFirst(confirmation: Confirmation, run: () => void) {
    window.dispatchEvent(new CustomEvent(confirmEvent, { detail: { ...confirmation, run } }));
}

export function onConfirmRequest(listen: (request: Confirmation & { run: () => void }) => void): () => void {
    const handler = (event: Event) => listen((event as CustomEvent<Confirmation & { run: () => void }>).detail);
    window.addEventListener(confirmEvent, handler);
    return () => window.removeEventListener(confirmEvent, handler);
}

export function runApproved(run: () => void) {
    approved = true;
    try {
        run();
    } finally {
        approved = false;
    }
}

const unguarded = [
    /^\/login(\/|$)/,
    /^\/register$/,
    /^\/forgot-password$/,
    /^\/reset-password$/,
    /^\/p\/[^/]+\/(login|login\/code|registrations)$/,
    /^\/logout$/,
    /^\/workspaces\/[^/]+\/switch$/,
    /^\/notifications\/[^/]+\/reading$/,
    /^\/import\/[^/]+$/,
    /^\/p\/[^/]+\/logout$/,
];

type Payload = Record<string, unknown> | FormData | undefined;

function field(data: Payload, key: string): unknown {
    if (!data) return undefined;
    return data instanceof FormData ? data.get(key) : data[key];
}

function describe(method: string, path: string, data: Payload): Confirmation {
    const count = (field(data, 'ids') as unknown[] | undefined)?.length ?? 1;
    const records = count === 1 ? 'this record' : `${count} records`;

    const importing = /^\/import\/([^/]+)\/[^/]+$/.exec(path);
    if (importing && method === 'post') {
        const rows = ((field(data, 'rows') as Array<Record<string, unknown>> | undefined) ?? []).filter(
            (row) => row._skip !== '1',
        );
        const kind = importing[1] === 'activities' ? 'tasks and activities' : importing[1];
        return {
            title: `Import ${rows.length} ${rows.length === 1 ? 'row' : 'rows'} of ${kind}?`,
            description: 'They are saved now. You can undo the whole import from Settings, Imports.',
            confirmLabel: 'Import',
        };
    }
    if (path.endsWith('/outcome'))
        return method === 'delete'
            ? {
                  title: 'Reopen this deal?',
                  description: 'It goes back on the board in the stage it closed from.',
                  confirmLabel: 'Reopen',
              }
            : field(data, 'outcome') === 'won'
              ? {
                    title: 'Mark this deal won?',
                    description: 'It closes as won and leaves the board. You can reopen it later.',
                    confirmLabel: 'Mark won',
                }
              : {
                    title: 'Mark this deal lost?',
                    description: 'It closes as lost and leaves the board. You can reopen it later.',
                    confirmLabel: 'Mark lost',
                    destructive: true,
                };
    if (path.endsWith('/completion'))
        return method === 'delete'
            ? {
                  title: 'Mark this not done?',
                  description: 'It goes back on the list of things to do.',
                  confirmLabel: 'Mark not done',
              }
            : { title: 'Mark this done?', confirmLabel: 'Mark done' };
    if (path === '/bulk') {
        const action = field(data, 'action');
        if (action === 'stage')
            return {
                title: count === 1 ? 'Move this deal to that stage?' : `Move ${count} deals to that stage?`,
                confirmLabel: 'Move',
            };
        if (action === 'owner') return { title: `Change the owner of ${records}?`, confirmLabel: 'Change owner' };
        if (action === 'tag') return { title: `Tag ${records}?`, confirmLabel: 'Tag' };
        if (action === 'untag') return { title: `Remove the tag from ${records}?`, confirmLabel: 'Remove tag' };
        if (action === 'delete')
            return {
                title: `Delete ${records}?`,
                description: 'They move to Settings, Deleted, where you can restore them.',
                confirmLabel: 'Delete',
                destructive: true,
            };
    }
    if (path.endsWith('/stage') && field(data, 'pipeline_stage_id'))
        return {
            title: 'Move this deal to that stage?',
            description: 'The move is recorded in its history.',
            confirmLabel: 'Move',
        };
    if (path.endsWith('/stage-order')) return { title: 'Reorder the stages?', confirmLabel: 'Reorder' };
    if (path === '/notifications/reading')
        return { title: 'Mark every notification read?', confirmLabel: 'Mark all read' };
    if (path.endsWith('/reading') && method === 'delete')
        return { title: 'Mark this notification unread?', confirmLabel: 'Mark unread' };
    if (path.endsWith('/restoration'))
        return {
            title: 'Restore this?',
            description: 'It comes back where it was before it was deleted.',
            confirmLabel: 'Restore',
        };
    if (path.endsWith('/revisions')) return { title: 'Start a new revision of this quote?', confirmLabel: 'Revise' };
    if (path.endsWith('/quotes')) return { title: 'Draft a quote from this deal?', confirmLabel: 'Draft quote' };
    if (/\/ai\//.test(path))
        return {
            title: 'Ask the assistant to do this?',
            description: 'It uses your AI allowance and saves what it writes on the record.',
            confirmLabel: 'Go ahead',
        };
    if (path === '/ai' && field(data, 'applies_changes') !== undefined)
        return field(data, 'applies_changes')
            ? {
                  title: 'Let the assistant make changes without asking?',
                  description:
                      'It will create and update records as soon as you ask, without a confirm. Every change stays in the history and can be undone.',
                  confirmLabel: 'Allow',
              }
            : { title: 'Make the assistant ask before each change?', confirmLabel: 'Ask first' };
    if (path === '/ai' && field(data, 'sends_messages') !== undefined)
        return field(data, 'sends_messages')
            ? {
                  title: 'Let the assistant send without asking?',
                  description:
                      'Messages and quotes will reach customers as soon as you ask, without a confirm. They cannot be taken back.',
                  confirmLabel: 'Allow sending',
                  destructive: true,
              }
            : { title: 'Make the assistant ask before sending anything?', confirmLabel: 'Ask first' };
    if (path === '/setup')
        return {
            title: 'Set this up?',
            description:
                'The pipelines, fields and tags you kept are added to the workspace. You can rename or remove them later.',
            confirmLabel: 'Set it up',
        };
    if (/^\/agents\/[^/]+\/runs$/.test(path))
        return {
            title: 'Run this agent now?',
            description: 'It uses your AI allowance. Its report lands in notifications.',
            confirmLabel: 'Run now',
        };
    if (/^\/agents\/[^/]+$/.test(path) && method === 'delete')
        return {
            title: 'Remove this agent?',
            description: 'It stops running. Its past runs and suggestions stay.',
            confirmLabel: 'Remove',
            destructive: true,
        };
    if (/^\/agents\/[^/]+$/.test(path) && field(data, 'enabled') !== undefined && Object.keys(data ?? {}).length > 0)
        return {
            title: field(data, 'enabled') ? 'Save and turn this agent on?' : 'Save and turn this agent off?',
            confirmLabel: 'Save',
        };
    if (path.endsWith('telegram-test')) return { title: 'Send a test alert to Telegram?', confirmLabel: 'Send test' };
    if (method === 'delete')
        return {
            title: 'Remove this?',
            description: 'This change takes effect at once.',
            confirmLabel: 'Remove',
            destructive: true,
        };

    return { title: 'Save this change?', description: 'This change takes effect at once.', confirmLabel: 'Save' };
}

export function guardChanges() {
    document.addEventListener(
        'submit',
        () => {
            submitting = true;
            setTimeout(() => {
                submitting = false;
            });
        },
        true,
    );

    const visit = router.visit.bind(router);
    router.visit = ((href, options = {}) => {
        const method = (options.method ?? 'get').toLowerCase();
        const url = new URL(typeof href === 'string' || href instanceof URL ? href : href.url, window.location.origin);
        if (method === 'get' || approved || submitting || unguarded.some((pattern) => pattern.test(url.pathname))) {
            return visit(href, options);
        }
        confirmFirst(describe(method, url.pathname, options.data as Payload), () => visit(href, options));
    }) as typeof router.visit;
}
