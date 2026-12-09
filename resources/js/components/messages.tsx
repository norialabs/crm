import { Link, useForm } from '@inertiajs/react';
import {
    ArrowDownLeft,
    ArrowUpRight,
    CalendarPlus,
    ChevronUp,
    Copy,
    ExternalLink,
    Eye,
    FileText,
    Mail,
    MessageSquareText,
    Phone,
    Reply,
    Send,
    Smartphone,
    User,
} from 'lucide-react';
import { useEffect, useRef, useState } from 'react';
import { DraftButton } from '@/components/assistant';
import {
    Badge,
    Button,
    Dialog,
    Field,
    Input,
    MenuHeader,
    RowActions,
    Segmented,
    Select,
    Textarea,
    cx,
    type MaybeAction,
} from '@/components/ui';
import { ago, dateTime, fullName } from '@/lib/format';
import { workspaceHeader } from '@/lib/http';
import { useTenant } from '@/layouts';
import type { Channel, Entity, Message, MessageTemplate } from '@/types';

export function WhatsAppIcon({ className }: { className?: string }) {
    return (
        <svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true" className={className}>
            <path d="M17.472 14.382c-.297-.149-1.758-.867-2.03-.967-.273-.099-.471-.148-.67.15-.197.297-.767.966-.94 1.164-.173.199-.347.223-.644.075-.297-.15-1.255-.463-2.39-1.475-.883-.788-1.48-1.761-1.653-2.059-.173-.297-.018-.458.13-.606.134-.133.298-.347.446-.52.149-.174.198-.298.298-.497.099-.198.05-.371-.025-.52-.075-.149-.669-1.612-.916-2.207-.242-.579-.487-.5-.669-.51-.173-.008-.371-.01-.57-.01-.198 0-.52.074-.792.372-.272.297-1.04 1.016-1.04 2.479 0 1.462 1.065 2.875 1.213 3.074.149.198 2.096 3.2 5.077 4.487.709.306 1.262.489 1.694.625.712.227 1.36.195 1.871.118.571-.085 1.758-.719 2.006-1.413.248-.694.248-1.289.173-1.413-.074-.124-.272-.198-.57-.347m-5.421 7.403h-.004a9.87 9.87 0 01-5.031-1.378l-.361-.214-3.741.982.998-3.648-.235-.374a9.86 9.86 0 01-1.51-5.26c.001-5.45 4.436-9.884 9.888-9.884 2.64 0 5.122 1.03 6.988 2.898a9.825 9.825 0 012.893 6.994c-.003 5.45-4.437 9.884-9.885 9.884m8.413-18.297A11.815 11.815 0 0012.05 0C5.495 0 .16 5.335.157 11.892c0 2.096.547 4.142 1.588 5.945L.057 24l6.305-1.654a11.882 11.882 0 005.683 1.448h.005c6.554 0 11.89-5.335 11.893-11.893a11.821 11.821 0 00-3.48-8.413Z" />
        </svg>
    );
}

export function channelIcon(channel: Channel) {
    return channel === 'email' ? Mail : channel === 'whatsapp' ? WhatsAppIcon : MessageSquareText;
}

export function whatsappLink(phone: string, text?: string): string | null {
    const digits = internationalDigits(phone);
    if (!digits) return null;
    return `https://wa.me/${digits}${text ? `?text=${encodeURIComponent(text)}` : ''}`;
}

export function smsLink(phone: string, text?: string): string {
    const digits = internationalDigits(phone);
    const to = digits ? `+${digits}` : phone.replace(/[^\d+]/g, '');
    return `sms:${to}${text ? `?&body=${encodeURIComponent(text)}` : ''}`;
}

export interface PhoneTarget {
    entity: Entity;
    id: string;
    name: string;
}

export function phoneActions(phone: string | null | undefined, target?: PhoneTarget): MaybeAction[] {
    if (!phone) return [];
    const whatsapp = whatsappLink(phone);
    return [
        { label: 'Call', icon: Phone, href: `tel:${phone}`, external: true },
        whatsapp &&
            (target
                ? {
                      label: 'WhatsApp',
                      icon: WhatsAppIcon,
                      onSelect: () => sendFromPhone({ ...target, phone, channel: 'whatsapp' }),
                  }
                : { label: 'WhatsApp', icon: WhatsAppIcon, href: whatsapp, external: true }),
        target
            ? {
                  label: 'Text',
                  icon: MessageSquareText,
                  onSelect: () => sendFromPhone({ ...target, phone, channel: 'sms' }),
              }
            : { label: 'Text', icon: MessageSquareText, href: smsLink(phone), external: true },
    ];
}

export function PhoneLinks({ phone, target }: { phone: string; target?: PhoneTarget }) {
    const whatsapp = whatsappLink(phone);
    const icon = 'flex size-9 items-center justify-center rounded-md transition-colors hover:bg-accent sm:size-6';

    if (target) {
        return (
            <span className="inline-flex items-center gap-0.5">
                {whatsapp && (
                    <button
                        type="button"
                        onClick={() => sendFromPhone({ ...target, phone, channel: 'whatsapp' })}
                        className={cx(icon, 'text-[#25D366]')}
                        aria-label={`WhatsApp ${phone}`}
                        title="Send on WhatsApp"
                    >
                        <WhatsAppIcon className="size-3.5" />
                    </button>
                )}
                <button
                    type="button"
                    onClick={() => sendFromPhone({ ...target, phone, channel: 'sms' })}
                    className={cx(icon, 'text-muted-foreground hover:text-foreground')}
                    aria-label={`Text ${phone}`}
                    title="Send a text"
                >
                    <MessageSquareText className="size-3.5" />
                </button>
            </span>
        );
    }

    return (
        <span className="inline-flex items-center gap-0.5">
            {whatsapp && (
                <a
                    href={whatsapp}
                    target="_blank"
                    rel="noreferrer"
                    className={cx(icon, 'text-[#25D366]')}
                    aria-label={`WhatsApp ${phone}`}
                    title="Open in WhatsApp"
                >
                    <WhatsAppIcon className="size-3.5" />
                </a>
            )}
            <a
                href={smsLink(phone)}
                className={cx(icon, 'text-muted-foreground hover:text-foreground')}
                aria-label={`Text ${phone}`}
                title="Send a text"
            >
                <MessageSquareText className="size-3.5" />
            </a>
        </span>
    );
}

export const channelLabels: Record<Channel, string> = { email: 'Email', whatsapp: 'WhatsApp', sms: 'SMS' };

export const SMS_OPT_OUT_ALLOWANCE = 15;

const GSM7_BASIC = new Set(
    '@£$¥èéùìòÇ\nØø\rÅåΔ_ΦΓΛΩΠΨΣΘΞÆæßÉ !"#¤%&\'()*+,-./0123456789:;<=>?¡ABCDEFGHIJKLMNOPQRSTUVWXYZÄÖÑÜ§¿abcdefghijklmnopqrstuvwxyzäöñüà',
);
const GSM7_EXTENDED = new Set('^{}\\[~]|€\f');

function normalizeSmsText(text: string): string {
    return text
        .replace(/[‘’]/g, "'")
        .replace(/[“”]/g, '"')
        .replace(/[–—]/g, '-')
        .replace(/…/g, '...')
        .replace(/\u200b|\u200c|\u200d|\ufeff/g, '')
        .replace(/\u00a0/g, ' ');
}

export function smsLength(text: string): { characters: number; limit: number; parts: number; unicode: boolean } {
    const normalized = normalizeSmsText(text);
    let units = 0;
    let unicode = false;
    for (const char of normalized) {
        if (GSM7_BASIC.has(char)) {
            units += 1;
        } else if (GSM7_EXTENDED.has(char)) {
            units += 2;
        } else {
            unicode = true;
            break;
        }
    }
    const characters = unicode ? normalized.length : units;
    const single = unicode ? 70 : 160;
    const multi = unicode ? 67 : 153;
    if (characters === 0) {
        return { characters: 0, limit: single - SMS_OPT_OUT_ALLOWANCE, parts: 0, unicode };
    }
    const total = characters + SMS_OPT_OUT_ALLOWANCE;
    const parts = total <= single ? 1 : Math.ceil(total / multi);
    const limit = (parts === 1 ? single : parts * multi) - SMS_OPT_OUT_ALLOWANCE;
    return { characters, limit, parts, unicode };
}

export function SmsLengthHint({ text }: { text: string }) {
    const { characters, limit, parts, unicode } = smsLength(text);
    const summary =
        parts === 0
            ? `${characters} / ${limit} chars`
            : `${characters} / ${limit} chars - ${parts} SMS${unicode ? ', Unicode' : ''}`;
    return (
        <p className={cx('text-xs', parts > 1 ? 'text-amber-600 dark:text-amber-400' : 'text-muted-foreground')}>
            {summary} (includes {SMS_OPT_OUT_ALLOWANCE}-char opt-out allowance)
        </p>
    );
}

export function statusTone(status: Message['status']) {
    return status === 'failed'
        ? 'destructive'
        : status === 'read' || status === 'delivered'
          ? 'success'
          : status === 'received'
            ? 'primary'
            : 'neutral';
}

export function MessageComposer({
    entity,
    id,
    phone,
    name,
    defaultChannel = 'email',
    defaultTo = '',
    defaultSubject = '',
}: {
    entity: Entity;
    id: string;
    phone?: string | null;
    name?: string;
    defaultChannel?: Channel;
    defaultTo?: string;
    defaultSubject?: string;
}) {
    const form = useForm({
        channel: defaultChannel,
        to: defaultTo,
        subject: defaultSubject,
        body: '',
        template: '',
        template_language: 'en',
        template_parameters: [] as string[],
    });
    const [templateMode, setTemplateMode] = useState(false);
    const showTemplate = templateMode && form.data.channel === 'whatsapp';

    return (
        <form
            className="space-y-2"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) => ({
                    ...data,
                    to: data.to || null,
                    subject: data.channel === 'email' ? data.subject : null,
                    template: showTemplate ? data.template : '',
                    template_parameters: showTemplate ? data.template_parameters : [],
                    body: showTemplate ? '' : data.body,
                }));
                form.post(`/records/${entity}/${id}/messages`, {
                    preserveScroll: true,
                    onSuccess: () => form.reset('body', 'subject', 'template', 'template_parameters'),
                });
            }}
        >
            <div className="flex flex-wrap items-center gap-2">
                <Segmented
                    value={form.data.channel}
                    onChange={(channel) => form.setData('channel', channel)}
                    options={[
                        { value: 'email', label: 'Email' },
                        { value: 'whatsapp', label: 'WhatsApp' },
                        { value: 'sms', label: 'SMS' },
                    ]}
                />
                <Input
                    dense
                    className="min-w-0 flex-1"
                    placeholder={form.data.channel === 'email' ? 'To: their email' : 'To: their phone'}
                    value={form.data.to}
                    onChange={(event) => form.setData('to', event.target.value)}
                />
            </div>
            {form.errors.channel && <p className="text-xs text-destructive">{form.errors.channel}</p>}
            {form.errors.to && <p className="text-xs text-destructive">{form.errors.to}</p>}
            {form.data.channel === 'email' && (
                <Field label="Subject" error={form.errors.subject}>
                    <Input
                        placeholder="What it is about"
                        dense
                        value={form.data.subject}
                        onChange={(event) => form.setData('subject', event.target.value)}
                    />
                </Field>
            )}
            {form.data.channel === 'whatsapp' && (
                <label className="flex items-center gap-2 text-sm">
                    <input
                        type="checkbox"
                        checked={showTemplate}
                        onChange={(event) => setTemplateMode(event.target.checked)}
                    />
                    Send an approved template
                </label>
            )}
            {showTemplate ? (
                <WhatsAppTemplateFields
                    name={form.data.template}
                    language={form.data.template_language}
                    parameters={form.data.template_parameters}
                    error={form.errors.template || form.errors.template_language || form.errors.template_parameters}
                    onChange={(name, language, parameters) =>
                        form.setData({
                            ...form.data,
                            template: name,
                            template_language: language,
                            template_parameters: parameters,
                        })
                    }
                />
            ) : (
                <Textarea
                    rows={3}
                    placeholder="Write a message"
                    value={form.data.body}
                    onChange={(event) => form.setData('body', event.target.value)}
                />
            )}
            {form.data.channel === 'sms' && <SmsLengthHint text={form.data.body} />}
            {form.errors.body && <p className="text-xs text-destructive">{form.errors.body}</p>}
            <div className="flex flex-wrap justify-end gap-2">
                {!showTemplate && (
                    <>
                        <BookingLinkButton
                            onPick={(link) =>
                                form.setData(
                                    'body',
                                    form.data.body.trim() ? `${form.data.body.trimEnd()}\n\n${link}` : link,
                                )
                            }
                        />
                        <TemplatePicker
                            channel={form.data.channel}
                            onPick={(template) =>
                                form.setData({
                                    ...form.data,
                                    subject: template.subject ?? form.data.subject,
                                    body: template.body,
                                })
                            }
                        />
                        <DraftButton
                            entity={entity}
                            id={id}
                            channel={form.data.channel}
                            seed={form.data.body}
                            onDraft={(draft) =>
                                form.setData({
                                    ...form.data,
                                    subject: draft.subject || form.data.subject,
                                    body: draft.body,
                                })
                            }
                        />
                        {form.data.channel !== 'email' && (
                            <Button
                                size="sm"
                                icon={<Smartphone />}
                                disabled={!form.data.body.trim()}
                                onClick={() =>
                                    sendFromPhone({
                                        entity,
                                        id,
                                        name: name ?? 'this record',
                                        phone: form.data.to || phone || null,
                                        body: form.data.body,
                                    })
                                }
                            >
                                From phone
                            </Button>
                        )}
                    </>
                )}
                <Button
                    size="sm"
                    tone="primary"
                    type="submit"
                    icon={<Send />}
                    loading={form.processing}
                    disabled={
                        showTemplate
                            ? !form.data.template || form.data.template_parameters.some((value) => !value.trim())
                            : !form.data.body.trim()
                    }
                >
                    Send
                </Button>
            </div>
        </form>
    );
}

interface ApprovedTemplate {
    name: string;
    language: string;
    body: string;
    parameters: number;
}

function WhatsAppTemplateFields({
    name,
    language,
    parameters,
    error,
    onChange,
}: {
    name: string;
    language: string;
    parameters: string[];
    error?: string;
    onChange: (name: string, language: string, parameters: string[]) => void;
}) {
    const [templates, setTemplates] = useState<ApprovedTemplate[]>([]);
    const [next, setNext] = useState('');
    const [feedback, setFeedback] = useState('');
    const [loading, setLoading] = useState(false);
    async function load(after = '') {
        setLoading(true);
        setFeedback('');
        try {
            const response = await fetch(`/messaging/whatsapp/templates?after=${encodeURIComponent(after)}`, {
                headers: { Accept: 'application/json', ...workspaceHeader() },
            });
            if (!response.ok) throw new Error();
            const body = (await response.json()) as {
                templates: ApprovedTemplate[];
                next: string;
                configured: boolean;
            };
            setTemplates((existing) => (after ? [...existing, ...body.templates] : body.templates));
            setNext(body.next);
            if (!body.configured) setFeedback('Connect a WhatsApp business account to load its approved templates.');
            else if (!body.templates.length && !body.next) setFeedback('No approved templates were returned.');
        } catch {
            setFeedback('Could not load approved templates.');
        } finally {
            setLoading(false);
        }
    }

    const selected = templates.find((template) => template.name === name && template.language === language);
    return (
        <div className="space-y-2">
            <div className="flex flex-wrap gap-2">
                <Button size="sm" loading={loading} onClick={() => void load(next)}>
                    {next ? 'Load more templates' : 'Load approved templates'}
                </Button>
                {templates.length > 0 && (
                    <Select
                        aria-label="Approved template"
                        value={selected ? JSON.stringify([name, language]) : ''}
                        onChange={(event) => {
                            const template = templates.find(
                                (item) => JSON.stringify([item.name, item.language]) === event.target.value,
                            );
                            if (template)
                                onChange(template.name, template.language, Array<string>(template.parameters).fill(''));
                        }}
                    >
                        <option value="">Choose approved template</option>
                        {templates.map((template) => {
                            const id = JSON.stringify([template.name, template.language]);
                            return (
                                <option key={id} value={id}>
                                    {template.name} ({template.language})
                                </option>
                            );
                        })}
                    </Select>
                )}
            </div>
            {feedback && <p className="text-xs text-muted-foreground">{feedback}</p>}
            <div className="grid gap-2 sm:grid-cols-2">
                <Field label="Approved template name" error={error}>
                    <Input
                        placeholder="template_name"
                        value={name}
                        onChange={(event) => onChange(event.target.value, language, parameters)}
                    />
                </Field>
                <Field label="Template language">
                    <Input
                        placeholder="en"
                        value={language}
                        onChange={(event) => onChange(name, event.target.value, parameters)}
                    />
                </Field>
            </div>
            {selected && <p className="whitespace-pre-line text-sm text-muted-foreground">{selected.body}</p>}
            {parameters.map((parameter, index) => (
                <Field label={`Parameter ${index + 1}`} key={index}>
                    <Input
                        placeholder={`Parameter ${index + 1}`}
                        value={parameter}
                        onChange={(event) =>
                            onChange(
                                name,
                                language,
                                parameters.map((value, i) => (i === index ? event.target.value : value)),
                            )
                        }
                    />
                </Field>
            ))}
            {!selected && parameters.length < 32 && (
                <Button size="sm" onClick={() => onChange(name, language, [...parameters, ''])}>
                    Add parameter
                </Button>
            )}
            {!selected && parameters.length > 0 && (
                <Button size="sm" onClick={() => onChange(name, language, parameters.slice(0, -1))}>
                    Remove last parameter
                </Button>
            )}
        </div>
    );
}

export interface PhoneSendRequest {
    entity: Entity;
    id: string;
    name: string;
    phone: string | null;
    body?: string;
    channel?: PhoneChannel;
    taskId?: string;
}

const phoneSendEvent = 'noria:phone-send';
const phoneStageKey = 'noria:phone-send-stage';

export function sendFromPhone(request: PhoneSendRequest) {
    window.dispatchEvent(new CustomEvent<PhoneSendRequest>(phoneSendEvent, { detail: request }));
}

export function internationalDigits(phone: string): string | null {
    let value = phone.trim().replace(/[\s\-.()]/g, '');
    if (value.startsWith('00')) value = `+${value.slice(2)}`;
    return /^\+[1-9]\d{7,14}$/.test(value) ? value.slice(1) : null;
}

type PhoneChannel = 'whatsapp' | 'sms';

function phoneLink(channel: PhoneChannel, phone: string, body: string): string | null {
    return channel === 'whatsapp' ? whatsappLink(phone, body) : smsLink(phone, body);
}

interface PipelineOption {
    id: string;
    name: string;
    stages: Array<{ id: string; name: string }>;
}

export function PhoneSend() {
    const [request, setRequest] = useState<PhoneSendRequest | null>(null);
    const [pipelines, setPipelines] = useState<PipelineOption[]>([]);

    useEffect(() => {
        const open = (event: Event) => setRequest((event as CustomEvent<PhoneSendRequest>).detail);
        window.addEventListener(phoneSendEvent, open);
        return () => window.removeEventListener(phoneSendEvent, open);
    }, []);

    useEffect(() => {
        if (!request || pipelines.length > 0) return;
        void fetch('/settings/pipelines', { headers: { Accept: 'application/json', ...workspaceHeader() } })
            .then((response) => (response.ok ? response.json() : { pipelines: [] }))
            .then((body: { pipelines: PipelineOption[] }) => setPipelines(body.pipelines));
    }, [request, pipelines.length]);

    return (
        <Dialog open={request !== null} onClose={() => setRequest(null)} title="Send from your phone">
            {request && (
                <PhoneSender
                    key={`${request.entity}:${request.id}:${request.channel ?? 'whatsapp'}:${request.taskId ?? ''}`}
                    request={request}
                    pipelines={pipelines}
                    onDone={() => setRequest(null)}
                />
            )}
        </Dialog>
    );
}

interface PhoneDraftPayload {
    body: string;
    task_id?: string;
    source?: string;
}

function PhoneSender({
    request,
    pipelines,
    onDone,
}: {
    request: PhoneSendRequest;
    pipelines: PipelineOption[];
    onDone: () => void;
}) {
    const [opened, setOpened] = useState(false);
    const [loadingDraft, setLoadingDraft] = useState(!request.body?.trim());
    const form = useForm({
        channel: (request.channel ?? 'whatsapp') as PhoneChannel,
        to: request.phone ?? '',
        body: request.body ?? '',
        stage_id: window.localStorage.getItem(phoneStageKey) ?? '',
        task_id: request.taskId ?? null,
    });
    const digits = internationalDigits(form.data.to);
    const unfilled = /\{\{\s*[a-z_]+\s*\}\}/.test(form.data.body);
    const stageKnown = pipelines.some((pipeline) => pipeline.stages.some((stage) => stage.id === form.data.stage_id));

    useEffect(() => {
        if (request.body?.trim()) return;
        let cancelled = false;
        const channel = request.channel ?? 'whatsapp';
        void fetch(`/records/${request.entity}/${request.id}/messages/phone/draft?channel=${channel}`, {
            headers: { Accept: 'application/json', ...workspaceHeader() },
        })
            .then((response) =>
                response.ok ? (response.json() as Promise<PhoneDraftPayload>) : ({ body: '' } as PhoneDraftPayload),
            )
            .then((draft) => {
                if (cancelled) return;
                if (draft.body) {
                    form.setData((current) => ({
                        ...current,
                        body: current.body || draft.body,
                        task_id: current.task_id ?? draft.task_id ?? null,
                    }));
                }
            })
            .finally(() => {
                if (!cancelled) setLoadingDraft(false);
            });
        return () => {
            cancelled = true;
        };
    }, [request.entity, request.id, request.body, request.channel]);

    return (
        <form
            className="space-y-3"
            onSubmit={(event) => {
                event.preventDefault();
                form.transform((data) => ({
                    ...data,
                    to: data.to || null,
                    stage_id: data.stage_id && stageKnown ? data.stage_id : null,
                }));
                form.post(`/records/${request.entity}/${request.id}/messages/phone`, {
                    preserveScroll: true,
                    onSuccess: onDone,
                });
            }}
        >
            <p className="text-sm text-muted-foreground">
                To <span className="font-medium text-foreground">{request.name}</span>. Open it on your phone, send it
                there, then mark it sent here.
            </p>
            <div className="flex flex-wrap items-center gap-2">
                <Segmented
                    value={form.data.channel}
                    onChange={(channel) => form.setData('channel', channel)}
                    options={[
                        { value: 'whatsapp', label: 'WhatsApp' },
                        { value: 'sms', label: 'SMS' },
                    ]}
                />
                <Input
                    dense
                    className="min-w-0 flex-1"
                    placeholder="Their phone, like +254 712 345678"
                    value={form.data.to}
                    onChange={(event) => form.setData('to', event.target.value)}
                />
            </div>
            {form.data.to && !digits && (
                <p className="text-xs text-destructive">Use the international number, starting with +.</p>
            )}
            {form.errors.to && <p className="text-xs text-destructive">{form.errors.to}</p>}
            {form.errors.channel && <p className="text-xs text-destructive">{form.errors.channel}</p>}
            <Textarea
                rows={6}
                placeholder={loadingDraft ? 'Preparing a starter message...' : 'Write the message'}
                value={form.data.body}
                onChange={(event) => form.setData('body', event.target.value)}
            />
            {form.data.channel === 'sms' && <SmsLengthHint text={form.data.body} />}
            <div className="flex flex-wrap items-center gap-2">
                <TemplatePicker
                    channel={form.data.channel}
                    onPick={(template) => form.setData('body', template.body)}
                />
                <DraftButton
                    entity={request.entity}
                    id={request.id}
                    channel={form.data.channel}
                    seed={form.data.body}
                    onDraft={(draft) => form.setData('body', draft.body)}
                />
            </div>
            {unfilled && <p className="text-xs text-destructive">Replace the merge fields before opening it.</p>}
            {form.errors.body && <p className="text-xs text-destructive">{form.errors.body}</p>}
            <Field label="Add a deal at" error={form.errors.stage_id}>
                <Select
                    value={stageKnown ? form.data.stage_id : ''}
                    placeholder="No deal"
                    onChange={(event) => {
                        form.setData('stage_id', event.target.value);
                        window.localStorage.setItem(phoneStageKey, event.target.value);
                    }}
                >
                    <option value="">No deal</option>
                    {pipelines.map((pipeline) => (
                        <optgroup key={pipeline.id} label={pipeline.name}>
                            {pipeline.stages.map((stage) => (
                                <option key={stage.id} value={stage.id}>
                                    {stage.name}
                                </option>
                            ))}
                        </optgroup>
                    ))}
                </Select>
            </Field>
            <div className="flex flex-wrap justify-end gap-2">
                <Button
                    size="sm"
                    icon={
                        form.data.channel === 'whatsapp' ? (
                            <WhatsAppIcon className="size-4 text-[#25D366]" />
                        ) : (
                            <MessageSquareText />
                        )
                    }
                    iconAfter={<ExternalLink />}
                    disabled={!digits || !form.data.body.trim() || unfilled}
                    onClick={() => {
                        const link = phoneLink(form.data.channel, form.data.to, form.data.body);
                        if (!link) return;
                        window.open(link, '_blank', 'noopener');
                        setOpened(true);
                    }}
                >
                    {form.data.channel === 'whatsapp' ? 'Open WhatsApp' : 'Open SMS'}
                </Button>
                <Button
                    size="sm"
                    tone={opened ? 'primary' : 'secondary'}
                    type="submit"
                    icon={<Send />}
                    loading={form.processing}
                    disabled={!form.data.body.trim() || unfilled}
                >
                    Mark sent
                </Button>
            </div>
        </form>
    );
}

function TemplatePicker({ channel, onPick }: { channel: Channel; onPick: (template: MessageTemplate) => void }) {
    const [open, setOpen] = useState(false);
    const [templates, setTemplates] = useState<MessageTemplate[] | null>(null);

    const show = async () => {
        setOpen(true);
        if (templates) return;
        const response = await fetch('/settings/templates', {
            headers: { Accept: 'application/json', ...workspaceHeader() },
        });
        const body = response.ok ? ((await response.json()) as { templates: MessageTemplate[] }) : { templates: [] };
        setTemplates(body.templates);
    };
    const usable = (templates ?? []).filter((template) => template.channel === channel);

    return (
        <>
            <Button size="sm" tone="ghost" icon={<FileText />} onClick={() => void show()}>
                Template
            </Button>
            <Dialog open={open} onClose={() => setOpen(false)} title="Insert a template">
                {templates === null ? (
                    <p className="text-sm text-muted-foreground">Loading...</p>
                ) : usable.length === 0 ? (
                    <p className="text-sm text-muted-foreground">
                        No templates for this channel yet. Add them under{' '}
                        <Link href="/settings/templates" className="text-primary hover:underline">
                            Settings, Templates
                        </Link>
                        .
                    </p>
                ) : (
                    <ul className="divide-y rounded-md border">
                        {usable.map((template) => (
                            <li key={template.id}>
                                <button
                                    type="button"
                                    className="w-full px-3 py-2 text-left hover:bg-accent"
                                    onClick={() => {
                                        onPick(template);
                                        setOpen(false);
                                    }}
                                >
                                    <span className="block text-sm font-medium">{template.name}</span>
                                    <span className="block truncate text-xs text-muted-foreground">
                                        {template.body}
                                    </span>
                                </button>
                            </li>
                        ))}
                    </ul>
                )}
            </Dialog>
        </>
    );
}

export function MessageItem({ message }: { message: Message }) {
    const [open, setOpen] = useState(false);
    const Icon = channelIcon(message.channel);

    return (
        <li className="border-b border-rule px-4 py-2.5 last:border-0">
            <button type="button" className="flex w-full items-start gap-3 text-left" onClick={() => setOpen(!open)}>
                <span
                    className={cx(
                        'mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-full',
                        message.direction === 'inbound'
                            ? 'bg-primary/10 text-primary'
                            : 'bg-secondary text-muted-foreground',
                    )}
                >
                    <Icon className="size-3.5" />
                </span>
                <span className="min-w-0 flex-1">
                    <span className="flex items-center gap-1.5 text-sm">
                        {message.direction === 'inbound' ? (
                            <ArrowDownLeft className="size-3 text-primary" />
                        ) : (
                            <ArrowUpRight className="size-3 text-muted-foreground" />
                        )}
                        <span className="truncate font-medium">
                            {message.direction === 'inbound'
                                ? (message.from_name ?? message.from_address)
                                : `${message.user?.name ?? 'You'} to ${message.to_addresses ?? ''}`}
                        </span>
                        {message.status !== 'received' && message.status !== 'sent' && (
                            <Badge tone={statusTone(message.status)}>{message.status}</Badge>
                        )}
                        {(message.clicks ?? 0) > 0 && (
                            <Badge tone="success">
                                {message.clicks === 1 ? 'Clicked' : `Clicked ${message.clicks} times`}
                            </Badge>
                        )}
                        {(message.clicks ?? 0) === 0 && (message.opens ?? 0) > 0 && <Badge>Opened</Badge>}
                    </span>
                    {message.subject && <span className="block truncate text-sm">{message.subject}</span>}
                    <span
                        className={cx('block text-xs text-muted-foreground', open ? 'whitespace-pre-line' : 'truncate')}
                    >
                        {open ? message.body_text : message.snippet}
                    </span>
                    {message.error && <span className="block text-xs text-destructive">{message.error}</span>}
                    <span className="figure text-[11px] text-muted-foreground">
                        {channelLabels[message.channel]}
                        {message.provider === 'phone' ? ' from your phone' : ''} - {ago(message.sent_at)}
                    </span>
                </span>
            </button>
            {open && (
                <div className="mt-1 flex justify-end gap-2">
                    {message.metadata?.whatsapp_media_id && (
                        <a
                            className="self-center text-xs text-primary hover:underline"
                            href={`/messages/${message.id}/attachment`}
                        >
                            Download attachment
                        </a>
                    )}
                    <Button size="sm" tone="ghost" icon={<ChevronUp />} onClick={() => setOpen(false)}>
                        Show less
                    </Button>
                </div>
            )}
        </li>
    );
}

interface BookingLink {
    title: string;
    minutes: number;
    url: string;
}

function BookingLinkButton({ onPick }: { onPick: (url: string) => void }) {
    const [open, setOpen] = useState(false);
    const [loading, setLoading] = useState(false);
    const [state, setState] = useState<{ connected: boolean; links: BookingLink[]; error?: string } | null>(null);

    const load = async () => {
        setOpen(!open);
        if (state || open) return;
        setLoading(true);
        try {
            const response = await fetch('/booking-links', {
                headers: { Accept: 'application/json', ...workspaceHeader() },
            });
            setState(await response.json());
        } catch {
            setState({ connected: true, links: [], error: 'Cal.com could not be reached.' });
        } finally {
            setLoading(false);
        }
    };

    const root = useRef<HTMLDivElement>(null);

    useEffect(() => {
        if (!open) return;
        const close = (event: MouseEvent | KeyboardEvent) => {
            if (event instanceof KeyboardEvent ? event.key === 'Escape' : !root.current?.contains(event.target as Node))
                setOpen(false);
        };
        document.addEventListener('mousedown', close);
        document.addEventListener('keydown', close);
        return () => {
            document.removeEventListener('mousedown', close);
            document.removeEventListener('keydown', close);
        };
    }, [open]);

    return (
        <div ref={root} className="relative">
            <Button size="sm" tone="ghost" icon={<CalendarPlus />} loading={loading} onClick={load}>
                Booking link
            </Button>
            {open && state && (
                <div className="absolute right-0 bottom-full z-20 mb-1 w-72 rounded-md border bg-card pb-1 shadow-lg">
                    <MenuHeader title="Booking links" onClose={() => setOpen(false)} />
                    {!state.connected && (
                        <p className="px-3 py-2 text-xs text-muted-foreground">
                            Connect Cal.com under{' '}
                            <Link href="/account" className="text-primary">
                                Your account
                            </Link>{' '}
                            to share booking links.
                        </p>
                    )}
                    {state.error && <p className="px-3 py-2 text-xs text-destructive">{state.error}</p>}
                    {state.connected && !state.error && state.links.length === 0 && (
                        <p className="px-3 py-2 text-xs text-muted-foreground">No public event types in Cal.com.</p>
                    )}
                    {state.links.map((link) => (
                        <button
                            key={link.url}
                            type="button"
                            className="flex w-full items-center justify-between gap-3 px-3 py-1.5 text-left text-sm hover:bg-accent"
                            onClick={() => {
                                onPick(link.url);
                                setOpen(false);
                            }}
                        >
                            <span className="truncate">{link.title}</span>
                            <span className="figure shrink-0 text-[11px] text-muted-foreground">
                                {link.minutes} min
                            </span>
                        </button>
                    ))}
                </div>
            )}
        </div>
    );
}

export function messageActions(message: Message, onRead: () => void): MaybeAction[] {
    const record = message.deal
        ? `/deals/${message.deal.id}`
        : message.contact
          ? `/contacts/${message.contact.id}`
          : null;

    return [
        { label: 'Read', icon: Eye, onSelect: onRead },
        record && { label: message.direction === 'inbound' ? 'Reply' : 'Follow up', icon: Reply, href: record },
        message.contact && { label: 'Open contact', icon: User, href: `/contacts/${message.contact.id}` },
        message.deal && { label: 'Open deal', icon: ExternalLink, href: `/deals/${message.deal.id}` },
        message.from_address && {
            label: 'Copy address',
            icon: Copy,
            onSelect: () => navigator.clipboard?.writeText(message.from_address ?? ''),
        },
    ];
}

export function MessageRow({
    message,
    actions,
    selected,
    onSelect,
}: {
    message: Message;
    actions?: MaybeAction[];
    selected?: boolean;
    onSelect?: () => void;
}) {
    const tenant = useTenant();
    const Icon = channelIcon(message.channel);
    const channelTone =
        message.channel === 'whatsapp'
            ? 'text-[#25D366]'
            : message.channel === 'sms'
              ? 'text-primary'
              : 'text-muted-foreground';

    return (
        <li
            className={cx(
                'flex items-start gap-2.5 border-b border-rule px-4 py-3 transition-colors last:border-0',
                onSelect && 'cursor-pointer hover:bg-accent/60',
                selected && 'bg-primary/6 ring-1 ring-inset ring-primary/20',
            )}
            onClick={(event) => {
                if (!onSelect) return;
                const target = event.target as HTMLElement;
                if (target.closest('a, button')) return;
                onSelect();
            }}
        >
            <Icon className={cx('mt-0.5 size-4 shrink-0', channelTone)} />
            <div className="min-w-0 flex-1">
                <div className="flex items-baseline justify-between gap-2">
                    <span className="flex min-w-0 flex-wrap items-center gap-1.5 text-sm">
                        {onSelect ? (
                            <button
                                type="button"
                                onClick={onSelect}
                                className={cx(
                                    'truncate text-left hover:text-primary',
                                    message.direction === 'inbound' ? 'font-semibold' : 'font-medium',
                                )}
                            >
                                {message.direction === 'inbound'
                                    ? (message.from_name ?? message.from_address)
                                    : `${message.user?.name ?? 'Sent'} to ${message.to_addresses ?? ''}`}
                            </button>
                        ) : (
                            <span className="truncate font-medium">
                                {message.direction === 'inbound'
                                    ? (message.from_name ?? message.from_address)
                                    : `${message.user?.name ?? 'Sent'} to ${message.to_addresses ?? ''}`}
                            </span>
                        )}
                        <Badge tone={statusTone(message.status)}>{message.status}</Badge>
                    </span>
                    <span
                        className="figure shrink-0 text-[11px] text-muted-foreground"
                        title={dateTime(message.sent_at, tenant.timezone)}
                    >
                        {ago(message.sent_at)}
                    </span>
                </div>
                {message.subject && <p className="mt-0.5 truncate text-sm font-medium">{message.subject}</p>}
                <p className="mt-0.5 truncate text-xs text-muted-foreground">{message.snippet}</p>
                {(message.contact || message.deal) && (
                    <div className="mt-1 flex flex-wrap items-center gap-2 text-xs">
                        {message.contact && (
                            <Link href={`/contacts/${message.contact.id}`} className="text-primary hover:underline">
                                {fullName(message.contact)}
                            </Link>
                        )}
                        {message.deal && (
                            <Link
                                href={`/deals/${message.deal.id}`}
                                className="text-muted-foreground hover:text-primary"
                            >
                                {message.deal.title}
                            </Link>
                        )}
                    </div>
                )}
            </div>
            {actions && <RowActions label={`Actions for ${message.subject ?? 'this message'}`} actions={actions} />}
        </li>
    );
}
