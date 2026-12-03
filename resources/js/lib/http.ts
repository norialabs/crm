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
