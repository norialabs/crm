use std::collections::BTreeMap;

use base64::Engine;
use base64::engine::general_purpose::{STANDARD_NO_PAD, URL_SAFE_NO_PAD};
use laravel::time::Timestamp;
use ring::hmac as ring_hmac;
use ring::rand::{SecureRandom, SystemRandom};
use ring::signature;
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use url::Url;

const TOTP_PERIOD: i64 = 30;
const TOTP_DIGITS: usize = 6;
const BASE32_ALPHABET: &[u8; 32] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";

#[derive(Debug, thiserror::Error)]
pub enum FactorError {
    #[error("the passkey response could not be verified")]
    Invalid,
    #[error("passkeys need APP_URL")]
    MissingAppUrl,
    #[error("the passkey response could not be verified: {0}")]
    Detail(String),
}

pub fn random_bytes(len: usize) -> Vec<u8> {
    let mut out = vec![0u8; len];
    SystemRandom::new().fill(&mut out).expect("system CSPRNG must succeed");
    out
}

fn base32_encode(input: &[u8]) -> String {
    let mut out = String::with_capacity((input.len() * 8).div_ceil(5));
    let mut buffer: u32 = 0;
    let mut bits: u32 = 0;
    for &byte in input {
        buffer = (buffer << 8) | u32::from(byte);
        bits += 8;
        while bits >= 5 {
            bits -= 5;
            let index = ((buffer >> bits) & 0x1f) as usize;
            out.push(BASE32_ALPHABET[index] as char);
        }
    }
    if bits > 0 {
        let index = ((buffer << (5 - bits)) & 0x1f) as usize;
        out.push(BASE32_ALPHABET[index] as char);
    }
    out
}

fn base32_decode(input: &str) -> Result<Vec<u8>, FactorError> {
    let mut out = Vec::with_capacity(input.len() * 5 / 8);
    let mut buffer: u32 = 0;
    let mut bits: u32 = 0;
    for ch in input.chars() {
        if ch == ' ' || ch == '=' {
            continue;
        }
        let upper = ch.to_ascii_uppercase();
        let val = match upper {
            'A'..='Z' => (upper as u8) - b'A',
            '2'..='7' => (upper as u8) - b'2' + 26,
            _ => return Err(FactorError::Invalid),
        };
        buffer = (buffer << 5) | u32::from(val);
        bits += 5;
        if bits >= 8 {
            bits -= 8;
            out.push(((buffer >> bits) & 0xff) as u8);
        }
    }
    Ok(out)
}

fn ct_eq(a: &[u8], b: &[u8]) -> bool {
    if a.len() != b.len() {
        return false;
    }
    let mut diff = 0u8;
    for (&x, &y) in a.iter().zip(b.iter()) {
        diff |= x ^ y;
    }
    diff == 0
}

pub fn new_secret() -> String {
    base32_encode(&random_bytes(20))
}

pub fn provisioning_uri(secret: &str, issuer: &str, account: &str) -> String {
    let label = form_urlencoded::byte_serialize(format!("{issuer}:{account}").as_bytes()).collect::<String>();
    let mut query = form_urlencoded::Serializer::new(String::new());
    query.append_pair("digits", "6");
    query.append_pair("issuer", issuer);
    query.append_pair("period", "30");
    query.append_pair("secret", secret);
    format!("otpauth://totp/{label}?{}", query.finish())
}

pub fn code(secret: &str, step: i64) -> Result<String, FactorError> {
    let key = base32_decode(secret)?;
    let counter = (step as u64).to_be_bytes();
    let hmac_key = ring_hmac::Key::new(ring_hmac::HMAC_SHA1_FOR_LEGACY_USE_ONLY, &key);
    let tag = ring_hmac::sign(&hmac_key, &counter);
    let sum = tag.as_ref();
    let offset = (sum[sum.len() - 1] & 0x0f) as usize;
    let value = u32::from_be_bytes([sum[offset], sum[offset + 1], sum[offset + 2], sum[offset + 3]]) & 0x7fff_ffff;
    Ok(format!("{:06}", value % 1_000_000))
}

pub fn step(now: Timestamp) -> i64 {
    now.as_second() / TOTP_PERIOD
}

pub fn verify(secret: &str, given: &str, now: Timestamp, last_step: Option<i64>) -> Option<i64> {
    let clean: String = given.trim().chars().filter(|ch| *ch != ' ').collect();
    if clean.len() != TOTP_DIGITS {
        return None;
    }
    let current = step(now);
    for candidate in [current, current - 1, current + 1] {
        if last_step.is_some_and(|last| candidate <= last) {
            continue;
        }
        let Ok(expected) = code(secret, candidate) else {
            return None;
        };
        if ct_eq(expected.as_bytes(), clean.as_bytes()) {
            return Some(candidate);
        }
    }
    None
}

pub fn recovery_codes() -> Vec<String> {
    (0..10)
        .map(|_| {
            let text = base32_encode(&random_bytes(5)).to_ascii_lowercase();
            format!("{}-{}", &text[..4], &text[4..])
        })
        .collect()
}

pub fn use_recovery_code(codes: &[String], given: &str) -> (Vec<String>, bool) {
    let clean = given.trim().to_ascii_lowercase();
    for (index, candidate) in codes.iter().enumerate() {
        if ct_eq(candidate.as_bytes(), clean.as_bytes()) {
            let mut left = Vec::with_capacity(codes.len() - 1);
            left.extend_from_slice(&codes[..index]);
            left.extend_from_slice(&codes[index + 1..]);
            return (left, true);
        }
    }
    (codes.to_vec(), false)
}

pub fn challenge() -> String {
    URL_SAFE_NO_PAD.encode(random_bytes(32))
}

#[derive(Clone, Debug)]
pub struct Party {
    pub id: String,
    pub origin: String,
}

impl Party {
    pub fn for_url(app_url: &str) -> Result<Self, FactorError> {
        let parsed = Url::parse(app_url).map_err(|_| FactorError::MissingAppUrl)?;
        let Some(host) = parsed.host_str() else {
            return Err(FactorError::MissingAppUrl);
        };
        let authority = match parsed.port() {
            Some(port) => format!("{host}:{port}"),
            None => host.to_owned(),
        };
        Ok(Self {
            id: host.to_owned(),
            origin: format!("{}://{authority}", parsed.scheme()),
        })
    }
}

#[derive(Clone, Debug, Deserialize, Serialize)]
pub struct Registration {
    pub client_data_json: String,
    pub attestation_object: String,
}

#[derive(Clone, Debug, Deserialize, Serialize)]
pub struct Assertion {
    pub credential_id: String,
    pub client_data_json: String,
    pub authenticator_data: String,
    pub signature: String,
}

#[derive(Clone, Debug)]
pub struct Credential {
    pub id: String,
    pub public_key: String,
    pub algorithm: i32,
    pub sign_count: i64,
}

pub fn verify_registration(
    party: &Party,
    expected_challenge: &str,
    registration: &Registration,
) -> Result<Credential, FactorError> {
    let client_data = decode_b64(&registration.client_data_json)?;
    check_client_data(&client_data, "webauthn.create", expected_challenge, &party.origin)?;

    let attestation = decode_b64(&registration.attestation_object)?;
    let (object, _) = read_cbor(&attestation)?;
    let Cbor::Map(fields) = object else {
        return Err(FactorError::Invalid);
    };
    let Some(Cbor::Bytes(auth_data)) = fields.get(&CborKey::Text("authData".to_owned())) else {
        return Err(FactorError::Invalid);
    };

    let parsed = parse_auth_data(party, auth_data)?;
    if (parsed.flags & 0x40) == 0 || parsed.rest.len() < 18 {
        return Err(FactorError::Invalid);
    }

    let id_len = u16::from_be_bytes([parsed.rest[16], parsed.rest[17]]) as usize;
    if parsed.rest.len() < 18 + id_len {
        return Err(FactorError::Invalid);
    }
    let credential_id = &parsed.rest[18..18 + id_len];
    let public_key = &parsed.rest[18 + id_len..];

    let (key, _) = read_cbor(public_key)?;
    let Cbor::Map(cose_key) = key else {
        return Err(FactorError::Invalid);
    };
    let Some(Cbor::Int(algorithm)) = cose_key.get(&CborKey::Int(3)) else {
        return Err(FactorError::Invalid);
    };
    let _ = build_verifier(&cose_key)?;

    Ok(Credential {
        id: URL_SAFE_NO_PAD.encode(credential_id),
        public_key: URL_SAFE_NO_PAD.encode(public_key),
        algorithm: *algorithm as i32,
        sign_count: i64::from(parsed.sign_count),
    })
}

pub fn verify_assertion(
    party: &Party,
    expected_challenge: &str,
    stored: &Credential,
    assertion: &Assertion,
) -> Result<i64, FactorError> {
    let client_data = decode_b64(&assertion.client_data_json)?;
    check_client_data(&client_data, "webauthn.get", expected_challenge, &party.origin)?;

    let auth_data = decode_b64(&assertion.authenticator_data)?;
    let parsed = parse_auth_data(party, &auth_data)?;
    let sig = decode_b64(&assertion.signature)?;

    let raw_key = decode_b64(&stored.public_key)?;
    let (key, _) = read_cbor(&raw_key)?;
    let Cbor::Map(cose_key) = key else {
        return Err(FactorError::Invalid);
    };
    let verifier = build_verifier(&cose_key)?;

    let client_hash = Sha256::digest(&client_data);
    let mut signed = Vec::with_capacity(auth_data.len() + client_hash.len());
    signed.extend_from_slice(&auth_data);
    signed.extend_from_slice(&client_hash);

    if !verifier.verify(&signed, &sig) {
        return Err(FactorError::Invalid);
    }

    let count = i64::from(parsed.sign_count);
    if (count > 0 || stored.sign_count > 0) && count <= stored.sign_count {
        return Err(FactorError::Detail(
            "the sign count went backwards, so the key may have been copied".to_owned(),
        ));
    }
    Ok(count)
}

fn decode_b64(text: &str) -> Result<Vec<u8>, FactorError> {
    let trimmed = text.trim_end_matches('=');
    URL_SAFE_NO_PAD
        .decode(trimmed)
        .or_else(|_| STANDARD_NO_PAD.decode(trimmed))
        .map_err(|_| FactorError::Invalid)
}

#[derive(Deserialize)]
struct ClientData {
    #[serde(rename = "type")]
    kind: String,
    challenge: String,
    origin: String,
}

fn check_client_data(raw: &[u8], kind: &str, expected_challenge: &str, origin: &str) -> Result<(), FactorError> {
    let data: ClientData = serde_json::from_slice(raw).map_err(|_| FactorError::Invalid)?;
    if data.kind != kind || data.challenge.trim_end_matches('=') != expected_challenge || data.origin != origin {
        return Err(FactorError::Invalid);
    }
    Ok(())
}

struct AuthData<'a> {
    flags: u8,
    sign_count: u32,
    rest: &'a [u8],
}

fn parse_auth_data<'a>(party: &Party, data: &'a [u8]) -> Result<AuthData<'a>, FactorError> {
    if data.len() < 37 {
        return Err(FactorError::Invalid);
    }
    let expected = Sha256::digest(party.id.as_bytes());
    if !ct_eq(&expected, &data[..32]) {
        return Err(FactorError::Invalid);
    }
    let flags = data[32];
    if (flags & 0x01) == 0 {
        return Err(FactorError::Invalid);
    }
    let sign_count = u32::from_be_bytes([data[33], data[34], data[35], data[36]]);
    Ok(AuthData {
        flags,
        sign_count,
        rest: &data[37..],
    })
}

enum KeyVerifier {
    P256(Vec<u8>),
    Ed25519(Vec<u8>),
    Rsa256(Vec<u8>),
}

impl KeyVerifier {
    fn verify(&self, message: &[u8], sig: &[u8]) -> bool {
        match self {
            KeyVerifier::P256(key) => signature::UnparsedPublicKey::new(&signature::ECDSA_P256_SHA256_ASN1, key)
                .verify(message, sig)
                .is_ok(),
            KeyVerifier::Ed25519(key) => signature::UnparsedPublicKey::new(&signature::ED25519, key)
                .verify(message, sig)
                .is_ok(),
            KeyVerifier::Rsa256(der) => signature::UnparsedPublicKey::new(&signature::RSA_PKCS1_2048_8192_SHA256, der)
                .verify(message, sig)
                .is_ok(),
        }
    }
}

fn build_verifier(key: &BTreeMap<CborKey, Cbor>) -> Result<KeyVerifier, FactorError> {
    let Some(Cbor::Int(algorithm)) = key.get(&CborKey::Int(3)) else {
        return Err(FactorError::Invalid);
    };
    match *algorithm {
        -7 => {
            let (Some(Cbor::Bytes(x)), Some(Cbor::Bytes(y))) = (key.get(&CborKey::Int(-2)), key.get(&CborKey::Int(-3)))
            else {
                return Err(FactorError::Invalid);
            };
            if x.len() > 32 || y.len() > 32 {
                return Err(FactorError::Invalid);
            }
            let mut uncompressed = vec![0u8; 65];
            uncompressed[0] = 0x04;
            uncompressed[1 + (32 - x.len())..33].copy_from_slice(x);
            uncompressed[33 + (32 - y.len())..65].copy_from_slice(y);
            Ok(KeyVerifier::P256(uncompressed))
        }
        -8 => {
            let Some(Cbor::Bytes(x)) = key.get(&CborKey::Int(-2)) else {
                return Err(FactorError::Invalid);
            };
            if x.len() != 32 {
                return Err(FactorError::Invalid);
            }
            Ok(KeyVerifier::Ed25519(x.clone()))
        }
        -257 => {
            let (Some(Cbor::Bytes(n)), Some(Cbor::Bytes(e))) = (key.get(&CborKey::Int(-1)), key.get(&CborKey::Int(-2)))
            else {
                return Err(FactorError::Invalid);
            };
            if n.len() < 256 || e.is_empty() {
                return Err(FactorError::Invalid);
            }
            Ok(KeyVerifier::Rsa256(der_rsa_public_key(n, e)))
        }
        other => Err(FactorError::Detail(format!("unsupported key algorithm {other}"))),
    }
}

fn der_rsa_public_key(n: &[u8], e: &[u8]) -> Vec<u8> {
    let mut seq_body = Vec::new();
    der_push_integer(&mut seq_body, n);
    der_push_integer(&mut seq_body, e);
    let mut out = Vec::with_capacity(seq_body.len() + 6);
    out.push(0x30);
    der_push_len(&mut out, seq_body.len());
    out.extend_from_slice(&seq_body);
    out
}

fn der_push_integer(out: &mut Vec<u8>, bytes: &[u8]) {
    let trimmed = match bytes.iter().position(|&b| b != 0) {
        Some(pos) => &bytes[pos..],
        None => &[0],
    };
    let needs_pad = (trimmed[0] & 0x80) != 0;
    out.push(0x02);
    der_push_len(out, trimmed.len() + usize::from(needs_pad));
    if needs_pad {
        out.push(0x00);
    }
    out.extend_from_slice(trimmed);
}

fn der_push_len(out: &mut Vec<u8>, len: usize) {
    if len < 128 {
        out.push(len as u8);
    } else if len < 256 {
        out.push(0x81);
        out.push(len as u8);
    } else {
        out.push(0x82);
        out.push((len >> 8) as u8);
        out.push((len & 0xff) as u8);
    }
}

#[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord)]
enum CborKey {
    Int(i64),
    Text(String),
}

#[derive(Clone, Debug)]
#[allow(dead_code)]
enum Cbor {
    Int(i64),
    Bytes(Vec<u8>),
    Text(String),
    Array(Vec<Cbor>),
    Map(BTreeMap<CborKey, Cbor>),
    Bool(bool),
    Null,
}

fn read_cbor(data: &[u8]) -> Result<(Cbor, &[u8]), FactorError> {
    let (&first, rest) = data.split_first().ok_or(FactorError::Invalid)?;
    let major = first >> 5;
    let info = first & 0x1f;
    let (length, rest) = cbor_length(info, rest)?;

    match major {
        0 => Ok((Cbor::Int(length as i64), rest)),
        1 => Ok((Cbor::Int(-1 - (length as i64)), rest)),
        2 => {
            let len = usize::try_from(length).map_err(|_| FactorError::Invalid)?;
            if rest.len() < len {
                return Err(FactorError::Invalid);
            }
            Ok((Cbor::Bytes(rest[..len].to_vec()), &rest[len..]))
        }
        3 => {
            let len = usize::try_from(length).map_err(|_| FactorError::Invalid)?;
            if rest.len() < len {
                return Err(FactorError::Invalid);
            }
            let text = String::from_utf8(rest[..len].to_vec()).map_err(|_| FactorError::Invalid)?;
            Ok((Cbor::Text(text), &rest[len..]))
        }
        4 => {
            if length > 1024 {
                return Err(FactorError::Invalid);
            }
            let mut items = Vec::with_capacity(length as usize);
            let mut cursor = rest;
            for _ in 0..length {
                let (item, next) = read_cbor(cursor)?;
                items.push(item);
                cursor = next;
            }
            Ok((Cbor::Array(items), cursor))
        }
        5 => {
            if length > 1024 {
                return Err(FactorError::Invalid);
            }
            let mut entries = BTreeMap::new();
            let mut cursor = rest;
            for _ in 0..length {
                let (key_val, next) = read_cbor(cursor)?;
                let key = match key_val {
                    Cbor::Int(n) => CborKey::Int(n),
                    Cbor::Text(s) => CborKey::Text(s),
                    _ => return Err(FactorError::Invalid),
                };
                let (value, next) = read_cbor(next)?;
                entries.insert(key, value);
                cursor = next;
            }
            Ok((Cbor::Map(entries), cursor))
        }
        7 => match info {
            20 => Ok((Cbor::Bool(false), rest)),
            21 => Ok((Cbor::Bool(true), rest)),
            22 | 23 => Ok((Cbor::Null, rest)),
            _ => Err(FactorError::Invalid),
        },
        _ => Err(FactorError::Invalid),
    }
}

fn cbor_length(info: u8, data: &[u8]) -> Result<(u64, &[u8]), FactorError> {
    match info {
        0..=23 => Ok((u64::from(info), data)),
        24 if !data.is_empty() => Ok((u64::from(data[0]), &data[1..])),
        25 if data.len() >= 2 => Ok((u64::from(u16::from_be_bytes([data[0], data[1]])), &data[2..])),
        26 if data.len() >= 4 => Ok((
            u64::from(u32::from_be_bytes([data[0], data[1], data[2], data[3]])),
            &data[4..],
        )),
        27 if data.len() >= 8 => Ok((
            u64::from_be_bytes([data[0], data[1], data[2], data[3], data[4], data[5], data[6], data[7]]),
            &data[8..],
        )),
        _ => Err(FactorError::Invalid),
    }
}
