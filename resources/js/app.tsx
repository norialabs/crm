import '../css/app.css';
import { createInertiaApp, router } from '@inertiajs/react';
import { AppLayout, GuestLayout, PortalGuestLayout, PortalLayout } from '@/layouts';
import { registerCurrencies } from '@/lib/format';
import { registerOffline } from '@/lib/offline';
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
        if (name === 'Error' || name === 'quotes/Public') return undefined;
        if (name === 'portal/Login' || name === 'portal/Code') return PortalGuestLayout;
        if (name.startsWith('portal/')) return PortalLayout;
        return guestPages.some((prefix) => name.startsWith(prefix)) ? GuestLayout : AppLayout;
    },
});

registerOffline();

if (import.meta.env.DEV && typeof document !== 'undefined') {
    document.addEventListener('laravel:restarted', (event) => {
        event.preventDefault();
        router.reload();
    });
}
