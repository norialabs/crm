import { router } from '@inertiajs/react';
import { xsrfToken } from '@/lib/http';
import type { SharedProps } from '@/types';

async function syncCaptures(workspace: string) {
    const registration = await navigator.serviceWorker.ready;
    registration.active?.postMessage({ type: 'sync', workspace, token: xsrfToken() });
}

export function registerOffline() {
    if (typeof window === 'undefined' || !('serviceWorker' in navigator) || import.meta.env.DEV) return;

    void navigator.serviceWorker.register('/sw.js');

    const remember = (props: SharedProps) => {
        const workspace = props.tenant?.workspace_id;
        if (!workspace) return;
        localStorage.setItem('noria.workspace', workspace);
        if (navigator.onLine) void syncCaptures(workspace);
    };

    router.on('navigate', (event) => remember(event.detail.page.props as unknown as SharedProps));
    window.addEventListener('online', () => {
        const workspace = localStorage.getItem('noria.workspace');
        if (workspace) void syncCaptures(workspace);
    });
}
