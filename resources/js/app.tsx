import '../css/app.css';
import { createInertiaApp, router } from '@inertiajs/react';
import { AppLayout, GuestLayout } from '@/layouts';

const guestPages = ['auth/', 'invitations/', 'workspaces/'];

void createInertiaApp({
    serverHead: true,
    progress: {
        color: 'oklch(0.5 0.19 260)',
    },
    layout: (name) => {
        if (name === 'Error') return undefined;
        return guestPages.some((prefix) => name.startsWith(prefix)) ? GuestLayout : AppLayout;
    },
});

if (import.meta.env.DEV && typeof document !== 'undefined') {
    document.addEventListener('laravel:restarted', (event) => {
        event.preventDefault();
        router.reload();
    });
}
