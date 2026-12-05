import '../css/app.css';
import { createInertiaApp, http, router } from '@inertiajs/react';
import { AppLayout, GuestLayout, PlatformLayout, PortalGuestLayout, PortalLayout } from '@/layouts';
import { registerCurrencies } from '@/lib/format';
import { ConfirmHost } from '@/components/ui';
import { followWorkspace, guardChanges, workspaceHeader } from '@/lib/http';
import { registerOffline } from '@/lib/offline';
import type { SharedProps } from '@/types';

const guestPages = ['auth/', 'invitations/', 'workspaces/', 'oauth/'];

void createInertiaApp({
    serverHead: true,
    progress: {
        color: 'oklch(0.5 0.19 260)',
    },
    withApp: (app, { page }) => {
        registerCurrencies((page.props as unknown as SharedProps).currencies);
        followWorkspace((page.props as unknown as SharedProps).tenant?.workspace_id);
        return (
            <>
                {app}
                <ConfirmHost />
            </>
        );
    },
    layout: (name) => {
        if (name === 'Error' || name === 'quotes/Public' || name === 'forms/Public') return undefined;
        if (name === 'portal/Login' || name === 'portal/Code') return PortalGuestLayout;
        if (name.startsWith('portal/')) return PortalLayout;
        if (name.startsWith('platform/')) return PlatformLayout;
        return guestPages.some((prefix) => name.startsWith(prefix)) ? GuestLayout : AppLayout;
    },
});

registerOffline();
guardChanges();

router.on('navigate', (event) =>
    followWorkspace((event.detail.page.props as unknown as SharedProps).tenant?.workspace_id),
);
http.onRequest((config) => ({ ...config, headers: { ...config.headers, ...workspaceHeader() } }));

if (import.meta.env.DEV && typeof document !== 'undefined') {
    document.addEventListener('laravel:restarted', (event) => {
        event.preventDefault();
        router.reload();
    });
}
