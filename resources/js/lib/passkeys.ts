import { postJSON } from '@/lib/http';

function toBytes(value: string): ArrayBuffer {
    const base64 = value
        .replace(/-/g, '+')
        .replace(/_/g, '/')
        .padEnd(Math.ceil(value.length / 4) * 4, '=');
    const binary = atob(base64);
    const bytes = new Uint8Array(binary.length);
    for (let index = 0; index < binary.length; index++) bytes[index] = binary.charCodeAt(index);
    return bytes.buffer;
}

function toText(buffer: ArrayBuffer): string {
    let binary = '';
    new Uint8Array(buffer).forEach((byte) => (binary += String.fromCharCode(byte)));
    return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

export function passkeysSupported(): boolean {
    return typeof window !== 'undefined' && typeof window.PublicKeyCredential !== 'undefined';
}

interface Descriptor {
    type: 'public-key';
    id: string;
}

interface CreationOptions {
    challenge: string;
    rp: { id: string; name: string };
    user: { id: string; name: string; displayName: string };
    pubKeyCredParams: Array<{ type: 'public-key'; alg: number }>;
    timeout: number;
    attestation: AttestationConveyancePreference;
    excludeCredentials: Descriptor[];
    authenticatorSelection: AuthenticatorSelectionCriteria;
}

interface RequestOptions {
    challenge: string;
    rpId: string;
    timeout: number;
    userVerification: UserVerificationRequirement;
    allowCredentials: Descriptor[];
}

export async function createPasskey(
    optionsUrl: string,
): Promise<{ client_data_json: string; attestation_object: string }> {
    const options = await postJSON<CreationOptions>(optionsUrl);
    const credential = (await navigator.credentials.create({
        publicKey: {
            ...options,
            challenge: toBytes(options.challenge),
            user: { ...options.user, id: toBytes(options.user.id) },
            excludeCredentials: options.excludeCredentials.map((item) => ({ ...item, id: toBytes(item.id) })),
        },
    })) as PublicKeyCredential | null;
    if (!credential) throw new Error('No passkey was created.');

    const response = credential.response as AuthenticatorAttestationResponse;
    return {
        client_data_json: toText(response.clientDataJSON),
        attestation_object: toText(response.attestationObject),
    };
}

export async function authenticateWithPasskey(optionsUrl: string, signInUrl: string): Promise<string> {
    const options = await postJSON<RequestOptions>(optionsUrl);
    const credential = (await navigator.credentials.get({
        publicKey: {
            ...options,
            challenge: toBytes(options.challenge),
            allowCredentials: options.allowCredentials.map((item) => ({ ...item, id: toBytes(item.id) })),
        },
    })) as PublicKeyCredential | null;
    if (!credential) throw new Error('No passkey was used.');

    const response = credential.response as AuthenticatorAssertionResponse;
    const result = await postJSON<{ redirect: string }>(signInUrl, {
        credential_id: toText(credential.rawId),
        client_data_json: toText(response.clientDataJSON),
        authenticator_data: toText(response.authenticatorData),
        signature: toText(response.signature),
    });

    return result.redirect;
}
