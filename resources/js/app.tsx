import '../css/app.css';
import { createInertiaApp, router } from '@inertiajs/react';
import { AppLayout, GuestLayout } from '@/layouts';
import { registerCurrencies } from '@/lib/format';
import type { SharedProps } from '@/types';

const guestPages = ['auth/', 'invitations/', 'workspaces/'];

void createInertiaApp({
    serverHead: true,
    progress: {
        color: 'oklch(0.5 0.19 260)',
    },
    withApp: (app, { page }) => {
        registerCurrencies((page.props as unknown as SharedProps).currencies);
        return app;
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
