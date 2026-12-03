import { router } from '@inertiajs/react';
import { xsrfToken } from '@/lib/http';
import type { SharedProps } from '@/types';

async function syncCaptures(slug: string) {
    const registration = await navigator.serviceWorker.ready;
    registration.active?.postMessage({ type: 'sync', slug, token: xsrfToken() });
}

export function registerOffline() {
    if (typeof window === 'undefined' || !('serviceWorker' in navigator) || import.meta.env.DEV) return;

    void navigator.serviceWorker.register('/sw.js');

    const remember = (props: SharedProps) => {
        const slug = props.tenant?.slug;
        if (!slug) return;
        localStorage.setItem('noria.workspace', slug);
        if (navigator.onLine) void syncCaptures(slug);
    };

    router.on('navigate', (event) => remember(event.detail.page.props as unknown as SharedProps));
    window.addEventListener('online', () => {
        const slug = localStorage.getItem('noria.workspace');
        if (slug) void syncCaptures(slug);
    });
}
