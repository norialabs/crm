import { Head } from '@inertiajs/react';
import { Sparkles } from 'lucide-react';
import { useState } from 'react';
import { ActionCard } from '@/components/assistant';
import { Button, Empty, PageHeader, Panel } from '@/components/ui';
import { ago } from '@/lib/format';
import type { AgentAction } from '@/types';

export default function Suggestions({ actions }: { actions: AgentAction[] }) {
    const [listed, setListed] = useState(actions);
    const waiting = listed.filter((action) => action.status === 'proposed').length;

    return (
        <>
            <Head title="Suggestions" />
            <PageHeader eyebrow="For you" title="Suggestions">
                <Button icon={<Sparkles />} onClick={() => window.dispatchEvent(new Event('open-ask'))}>
                    Ask
                </Button>
            </PageHeader>
            <div className="max-w-3xl p-4 sm:p-6">
                <Panel title="Waiting for you" note={`${waiting} to decide`} flush>
                    {listed.length === 0 ? (
                        <Empty title="Nothing waiting">
                            Changes the assistant proposes wait here until you confirm or dismiss them.
                        </Empty>
                    ) : (
                        <ul className="divide-y">
                            {listed.map((action) => (
                                <li key={action.id} className="space-y-1 px-4 py-3">
                                    <ActionCard
                                        action={action}
                                        onChange={(next) =>
                                            setListed((current) =>
                                                current.map((entry) => (entry.id === next.id ? next : entry)),
                                            )
                                        }
                                    />
                                    <p className="figure text-[11px] text-muted-foreground">{ago(action.created_at)}</p>
                                </li>
                            ))}
                        </ul>
                    )}
                </Panel>
            </div>
        </>
    );
}
