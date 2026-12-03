import { ArrowLeft } from 'lucide-react';
import { Head, Link } from '@inertiajs/react';
import { Logo } from '@/components/brand';

interface Props {
    error: {
        status: number;
        message: string;
    };
}

const headlines: Record<number, string> = {
    403: "You don't have access to this.",
    404: "This page doesn't exist, or it isn't yours to see.",
    419: 'This page expired. Reload and try again.',
    500: 'Something broke on our side.',
};

export default function Error({ error }: Props) {
    return (
        <>
            <Head title={String(error.status)} />
            <div className="flex min-h-dvh items-center justify-center px-6">
                <main className="max-w-md space-y-4">
                    <Logo className="mb-10 h-8" />
                    <p className="figure text-sm text-muted-foreground">{error.status}</p>
                    <h1 className="font-display text-2xl font-semibold">{headlines[error.status] ?? error.message}</h1>
                    <Link
                        href="/workspaces"
                        className="inline-flex items-center gap-1.5 text-sm text-primary hover:underline [&_svg]:size-4"
                    >
                        <ArrowLeft />
                        Workspaces
                    </Link>
                </main>
            </div>
        </>
    );
}
