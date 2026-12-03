const SHELL = 'noria-shell-v3';
const ASSETS = 'noria-assets-v1';
const SHELL_FILES = ['/capture.html', '/brand/favicon.svg', '/brand/icon-192.png'];
const DB = 'noria-capture';
const STORE = 'items';

self.addEventListener('install', (event) => {
    event.waitUntil(
        caches
            .open(SHELL)
            .then((cache) => cache.addAll(SHELL_FILES))
            .then(() => self.skipWaiting()),
    );
});

self.addEventListener('activate', (event) => {
    event.waitUntil(
        caches
            .keys()
            .then((keys) =>
                Promise.all(keys.filter((key) => key !== SHELL && key !== ASSETS).map((key) => caches.delete(key))),
            )
            .then(() => self.clients.claim()),
    );
});

self.addEventListener('fetch', (event) => {
    const request = event.request;
    if (request.method !== 'GET') return;
    const url = new URL(request.url);
    if (url.origin !== self.location.origin) return;

    if (url.pathname.startsWith('/build/')) {
        event.respondWith(
            caches.match(request).then(
                (hit) =>
                    hit ||
                    fetch(request).then((response) => {
                        if (response.ok) {
                            const copy = response.clone();
                            caches.open(ASSETS).then((cache) => cache.put(request, copy));
                        }
                        return response;
                    }),
            ),
        );
        return;
    }

    if (url.pathname === '/capture.html') {
        event.respondWith(fetch(request).catch(() => caches.match('/capture.html')));
        return;
    }

    if (SHELL_FILES.includes(url.pathname)) {
        event.respondWith(fetch(request).catch(() => caches.match(url.pathname)));
        return;
    }

    if (request.mode === 'navigate') {
        event.respondWith(fetch(request).catch(() => Response.redirect('/capture.html?unreachable=1', 302)));
    }
});

function open() {
    return new Promise((resolve, reject) => {
        const request = indexedDB.open(DB, 1);
        request.onupgradeneeded = () => request.result.createObjectStore(STORE, { keyPath: 'id' });
        request.onsuccess = () => resolve(request.result);
        request.onerror = () => reject(request.error);
    });
}

function transact(mode, work) {
    return open().then(
        (db) =>
            new Promise((resolve, reject) => {
                const tx = db.transaction(STORE, mode);
                const result = work(tx.objectStore(STORE));
                tx.oncomplete = () => resolve(result instanceof IDBRequest ? result.result : result);
                tx.onerror = () => reject(tx.error);
            }),
    );
}

const queued = () => transact('readonly', (store) => store.getAll());

async function sync(workspace, token) {
    const all = await queued();
    const items = all.filter((item) => !item.workspace || item.workspace === workspace);
    const elsewhere = all.length > items.length;
    if (items.length === 0) return { pending: all.length, synced: 0, elsewhere };

    const response = await fetch('/captures', {
        method: 'POST',
        credentials: 'same-origin',
        headers: {
            'Content-Type': 'application/json',
            Accept: 'application/json',
            'X-XSRF-TOKEN': token,
            'X-Workspace': workspace,
        },
        body: JSON.stringify({
            items: items.map(({ id, kind, text, due_at }) => ({ id, kind, text, due_at: due_at || null })),
        }),
    });
    if (response.status === 401 || response.status === 419) return { pending: all.length, synced: 0, signedOut: true };
    if (response.status === 409) return { pending: all.length, synced: 0, elsewhere: true };
    if (!response.ok) return { pending: all.length, synced: 0, failed: true };

    const { saved } = await response.json();
    await transact('readwrite', (store) => saved.forEach((id) => store.delete(id)));

    return { pending: all.length - saved.length, synced: saved.length, elsewhere };
}

self.addEventListener('message', (event) => {
    const { type, item, workspace, token } = event.data || {};
    const reply = (value) => event.ports[0]?.postMessage(value);
    const task =
        type === 'queue'
            ? transact('readwrite', (store) => store.put(item))
                  .then(() => queued())
                  .then((items) => ({ pending: items.length }))
            : type === 'sync' && workspace
              ? sync(workspace, token)
              : queued().then((items) => ({ pending: items.length, items }));

    event.waitUntil(task.then(reply, (error) => reply({ error: String(error) })));
});
