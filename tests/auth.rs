mod support;

use app::factors;
use app::mail::{AccountDeletedEmail, PasswordChangedEmail, SignInCodeEmail};
use app::models::{Deal, Passkey, Role, User, UserIdentity};
use base64::Engine;
use base64::engine::general_purpose::URL_SAFE_NO_PAD;
use laravel::auth::social::{self, Provider};
use laravel::db;
use laravel::http::client::Attachment as Upload;
use laravel::mail::{self, MailFake};
use laravel::model::{create, update};
use laravel::storage;
use laravel::testing::prelude::*;
use ring::rand::SystemRandom;
use ring::signature::{ECDSA_P256_SHA256_ASN1_SIGNING, EcdsaKeyPair, KeyPair};
use sha2::{Digest, Sha256};
use support::{deal, member_of, owner_with_workspace, path, reload};

fn with_google() -> Application {
    app::testing::configure()
        .with_envs([
            ("GOOGLE_CLIENT_ID", "client-id"),
            ("GOOGLE_CLIENT_SECRET", "client-secret"),
        ])
        .create()
}

async fn send_code(app: &Application, mail: &MailFake, email: &str) -> String {
    app.post("/login/code").form([("email", email)]).await.assert_redirect();

    mail.queued::<SignInCodeEmail>()
        .last()
        .expect("a sign-in code email")
        .mailable()
        .code
        .clone()
}

#[laravel::test]
async fn an_emailed_code_signs_a_person_in(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let mail = mail::fake();

    let code = send_code(&app, &mail, &user.email.to_uppercase()).await;
    mail.assert_queued_where::<SignInCodeEmail>(|email| {
        email.has_to(user.email.as_str()) && email.subject() == format!("{code} is your Noria CRM sign-in code")
    });

    app.get(format!("/login/code?email={}", user.email))
        .await
        .assert_inertia()
        .component("auth/Code")
        .equals("email", user.email.as_str());

    app.post("/login/code/verify")
        .form([("email", user.email.as_str()), ("code", code.as_str())])
        .await
        .assert_redirect_to("/workspaces")
        .assert_authenticated_as(&user);

    Ok(())
}

#[laravel::test]
async fn a_code_works_once(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let mail = mail::fake();
    let code = send_code(&app, &mail, &user.email).await;
    let attempt = [("email", user.email.as_str()), ("code", code.as_str())];

    app.post("/login/code/verify")
        .form(attempt)
        .await
        .assert_authenticated();

    app.post("/login/code/verify")
        .form(attempt)
        .await
        .assert_invalid(&["code"])
        .assert_guest();

    Ok(())
}

#[laravel::test]
async fn five_wrong_codes_lock_out_even_the_right_one(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let mail = mail::fake();
    let code = send_code(&app, &mail, &user.email).await;
    let wrong = if code == "000000" { "111111" } else { "000000" };

    for _ in 0..5 {
        app.post("/login/code/verify")
            .form([("email", user.email.as_str()), ("code", wrong)])
            .await
            .assert_invalid(&["code"]);
    }

    app.post("/login/code/verify")
        .form([("email", user.email.as_str()), ("code", code.as_str())])
        .await
        .assert_invalid(&["code"])
        .assert_guest();

    Ok(())
}

#[laravel::test]
async fn codes_cannot_be_asked_for_endlessly(app: Application) -> laravel::Result<()> {
    let _mail = mail::fake();

    for _ in 0..3 {
        app.post("/login/code")
            .form([("email", "someone@example.com")])
            .await
            .assert_redirect();
    }

    app.post("/login/code")
        .form([("email", "someone@example.com")])
        .await
        .assert_invalid(&["email"]);

    Ok(())
}

#[laravel::test]
async fn a_new_email_confirmed_by_code_sets_up_a_workspace_without_a_password(app: Application) -> laravel::Result<()> {
    let mail = mail::fake();
    let code = send_code(&app, &mail, "wanjiku@example.com").await;

    let verified = app
        .post("/login/code/verify")
        .form([("email", "wanjiku@example.com"), ("code", code.as_str())])
        .await;
    verified.assert_redirect_to("/register").assert_guest();

    app.get("/register")
        .with_cookies_from(&verified)
        .await
        .assert_inertia()
        .component("auth/Register")
        .equals("email", "wanjiku@example.com");

    app.post("/register")
        .with_cookies_from(&verified)
        .form([
            ("name", "Wanjiku Kamau"),
            ("workspace", "Noria Technologies"),
            ("currency", "KES"),
        ])
        .await
        .assert_redirect_to("/")
        .assert_authenticated();

    let user = User::first_where(User::email.eq("wanjiku@example.com"))
        .await?
        .expect("user");
    assert!(user.password.is_none());
    assert!(user.email_verified_at.is_some());

    Ok(())
}

#[laravel::test]
async fn finishing_sign_up_needs_a_confirmed_email(app: Application) -> laravel::Result<()> {
    app.post("/register")
        .form([("name", "Mallory"), ("workspace", "Mallory Ltd"), ("currency", "KES")])
        .await
        .assert_redirect_to("/register")
        .assert_guest();

    assert_eq!(User::query().count().await?, 0);

    Ok(())
}

#[laravel::test]
async fn confirming_an_unverified_address_clears_the_password_someone_else_chose(
    app: Application,
) -> laravel::Result<()> {
    let mut squatted = User::factory().create().await?;
    update!(squatted {
        email_verified_at: None::<laravel::time::Timestamp>
    })
    .await?;
    let mail = mail::fake();
    let code = send_code(&app, &mail, &squatted.email).await;

    app.post("/login/code/verify")
        .form([("email", squatted.email.as_str()), ("code", code.as_str())])
        .await
        .assert_authenticated_as(&squatted);

    let owner = User::find_or_fail(squatted.id).await?;
    assert!(owner.password.is_none());
    assert!(owner.email_verified_at.is_some());

    Ok(())
}

#[laravel::test]
async fn the_sign_in_page_offers_only_the_providers_that_are_configured(_app: Application) -> laravel::Result<()> {
    app::testing::configure()
        .create()
        .get("/login")
        .await
        .assert_inertia()
        .component("auth/Login")
        .has_count("providers", 0);

    with_google()
        .get("/login")
        .await
        .assert_inertia()
        .has_count("providers", 1)
        .equals("providers.0.name", "google")
        .equals("providers.0.label", "Google");

    Ok(())
}

#[laravel::test(app = with_google)]
async fn google_signs_in_the_person_with_that_verified_email_and_links_them(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-123")
            .name("Wanjiku")
            .verified_email(user.email.clone()),
    );

    app.get("/auth/google/redirect").await.assert_redirect();
    social.assert_redirected(Provider::GOOGLE);

    app.get("/auth/google/callback")
        .await
        .assert_redirect_to("/workspaces")
        .assert_authenticated_as(&user);

    let identity = UserIdentity::first_where(UserIdentity::subject.eq("google-123"))
        .await?
        .expect("identity");
    assert_eq!(identity.user_id, user.id);
    assert_eq!(identity.provider, "google");

    app.get("/auth/google/callback").await.assert_authenticated_as(&user);
    assert_eq!(UserIdentity::query().count().await?, 1);

    Ok(())
}

#[laravel::test(app = with_google)]
async fn a_linked_google_account_signs_in_after_its_email_changes(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-123").verified_email(user.email.clone()),
    );
    app.get("/auth/google/callback").await.assert_authenticated_as(&user);

    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-123").verified_email("renamed@example.com"),
    );
    app.get("/auth/google/callback").await.assert_authenticated_as(&user);

    Ok(())
}

#[laravel::test(app = with_google)]
async fn a_new_google_user_finishes_sign_up_with_their_name_filled_in(app: Application) -> laravel::Result<()> {
    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-456")
            .name("Baraka Otieno")
            .verified_email("Baraka@Example.com"),
    );

    let back = app.get("/auth/google/callback").await;
    back.assert_redirect_to("/register").assert_guest();

    app.get("/register")
        .with_cookies_from(&back)
        .await
        .assert_inertia()
        .equals("email", "baraka@example.com")
        .equals("name", "Baraka Otieno")
        .equals("provider", "Google");

    app.post("/register")
        .with_cookies_from(&back)
        .form([
            ("name", "Baraka Otieno"),
            ("workspace", "Otieno Traders"),
            ("currency", "KES"),
        ])
        .await
        .assert_redirect_to("/");

    let user = User::first_where(User::email.eq("baraka@example.com"))
        .await?
        .expect("user");
    let identity = UserIdentity::first_where(UserIdentity::user_id.eq(user.id))
        .await?
        .expect("identity");
    assert_eq!(identity.subject, "google-456");

    Ok(())
}

#[laravel::test(app = with_google)]
async fn google_without_a_verified_email_is_sent_back_to_sign_in(app: Application) -> laravel::Result<()> {
    let user = User::factory().create().await?;
    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-789").unverified_email(user.email.clone()),
    );

    app.get("/auth/google/callback")
        .await
        .assert_redirect_to("/login")
        .assert_guest();

    assert_eq!(UserIdentity::query().count().await?, 0);

    Ok(())
}

#[laravel::test(app = with_google)]
async fn cancelling_at_google_returns_to_sign_in(app: Application) -> laravel::Result<()> {
    let _social = social::fake().denied(Provider::GOOGLE);

    app.get("/auth/google/callback")
        .await
        .assert_redirect_to("/login")
        .assert_guest();

    Ok(())
}

#[laravel::test(app = with_google)]
async fn providers_outside_the_list_are_not_found(app: Application) -> laravel::Result<()> {
    app.get("/auth/github/redirect").await.assert_not_found();
    app.get("/auth/github/callback").await.assert_not_found();

    Ok(())
}

#[laravel::test(app = with_google)]
async fn a_signed_in_person_links_and_unlinks_google_from_their_account(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let account = path(&workspace, "/account");
    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-321").verified_email("personal@gmail.com"),
    );

    let started = app
        .get(format!("/auth/google/redirect?to={account}"))
        .acting_as(&owner)
        .await;

    app.get("/auth/google/callback")
        .with_cookies_from(&started)
        .acting_as(&owner)
        .await
        .assert_redirect_to(&account);

    let page = app.get(&account).acting_as(&owner).await;
    page.assert_inertia()
        .component("account/Show")
        .has_count("identities", 1)
        .equals("identities.0.email", "personal@gmail.com")
        .equals("has_password", true);

    let identity = UserIdentity::first_where(UserIdentity::user_id.eq(owner.id))
        .await?
        .expect("identity");

    app.delete(format!("{account}/identities/{}", identity.id))
        .acting_as(&owner)
        .await
        .assert_redirect();

    assert_eq!(UserIdentity::query().count().await?, 0);

    Ok(())
}

#[laravel::test(app = with_google)]
async fn a_google_account_linked_to_someone_else_is_not_moved(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let other = User::factory().create().await?;
    let _social = social::fake().with(
        Provider::GOOGLE,
        social::User::fake("google-999").verified_email(other.email.clone()),
    );
    app.get("/auth/google/callback").await.assert_authenticated_as(&other);

    app.get("/auth/google/callback")
        .acting_as(&owner)
        .await
        .assert_redirect_to("/workspaces");

    let identity = UserIdentity::first_where(UserIdentity::subject.eq("google-999"))
        .await?
        .expect("identity");
    assert_eq!(identity.user_id, other.id);

    app.get(path(&workspace, "/account"))
        .acting_as(&owner)
        .await
        .assert_inertia()
        .has_count("identities", 0);

    Ok(())
}

#[laravel::test]
async fn a_password_is_optional_and_can_be_set_changed_and_removed(app: Application) -> laravel::Result<()> {
    let mail = mail::fake();
    let (mut owner, workspace) = owner_with_workspace("Acme").await?;
    update!(owner {
        password: None::<laravel::hash::PasswordHash>
    })
    .await?;
    let password = path(&workspace, "/account/password");

    app.put(&password)
        .acting_as(&owner)
        .form([
            ("password", "first-long-passphrase"),
            ("password_confirmation", "first-long-passphrase"),
        ])
        .await
        .assert_redirect();
    mail.assert_queued_where::<PasswordChangedEmail>(|email| email.subject() == "Your Noria CRM password was set");

    let login = app
        .post("/login")
        .form([("email", owner.email.as_str()), ("password", "first-long-passphrase")])
        .await;
    login.assert_redirect_to("/login/two-factor");
    let code = mail
        .queued::<SignInCodeEmail>()
        .into_iter()
        .rev()
        .find(|queued| queued.has_to(owner.email.as_str()))
        .expect("factor email code")
        .mailable()
        .code
        .clone();
    app.post("/login/two-factor")
        .with_cookies_from(&login)
        .form([("email_code", code.as_str())])
        .await
        .assert_authenticated_as(&owner);

    let owner = User::find_or_fail(owner.id).await?;

    app.put(&password)
        .acting_as(&owner)
        .form([
            ("password", "second-long-passphrase"),
            ("password_confirmation", "second-long-passphrase"),
        ])
        .await
        .assert_invalid(&["current_password"]);

    app.put(&password)
        .acting_as(&owner)
        .form([
            ("current_password", "first-long-passphrase"),
            ("password", "second-long-passphrase"),
            ("password_confirmation", "second-long-passphrase"),
        ])
        .await
        .assert_redirect();

    let owner = User::find_or_fail(owner.id).await?;

    app.delete(&password)
        .acting_as(&owner)
        .form([("current_password", "wrong-passphrase")])
        .await
        .assert_invalid(&["current_password"]);

    app.delete(&password)
        .acting_as(&owner)
        .form([("current_password", "second-long-passphrase")])
        .await
        .assert_redirect();
    mail.assert_queued_where::<PasswordChangedEmail>(|email| email.subject() == "Your Noria CRM password was removed");

    assert!(User::find_or_fail(owner.id).await?.password.is_none());

    app.post("/login")
        .form([("email", owner.email.as_str()), ("password", "second-long-passphrase")])
        .await
        .assert_guest();

    Ok(())
}

#[laravel::test]
async fn an_invited_person_joins_without_a_password(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (_, token) =
        app::actions::workspaces::invite(workspace.id, owner.id, "amina@example.com", app::models::Role::Member)
            .await?;

    app.post(format!("/invitations/{token}"))
        .form([("name", "Amina")])
        .await
        .assert_redirect_to(path(&workspace, ""))
        .assert_authenticated();

    let joined = User::first_where(User::email.eq("amina@example.com"))
        .await?
        .expect("user");
    assert!(joined.password.is_none());

    Ok(())
}

#[laravel::test]
async fn opening_an_invitation_signed_out_returns_there_after_sign_in(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let invitee = User::factory().create().await?;
    let (_, token) =
        app::actions::workspaces::invite(workspace.id, owner.id, &invitee.email, app::models::Role::Member).await?;
    let mail = mail::fake();

    let opened = app.get(format!("/invitations/{token}")).await;

    app.post("/login/code")
        .with_cookies_from(&opened)
        .form([("email", invitee.email.as_str())])
        .await;
    let code = mail.queued::<SignInCodeEmail>()[0].mailable().code.clone();

    app.post("/login/code/verify")
        .with_cookies_from(&opened)
        .form([("email", invitee.email.as_str()), ("code", code.as_str())])
        .await
        .assert_redirect_to(laravel::url::to(&format!("/invitations/{token}")));

    Ok(())
}

#[test]
fn totp_codes_match_rfc6238_and_enforce_window_and_replay() {
    let secret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ";
    let t59 = laravel::time::Timestamp::from_second(59).unwrap();
    assert_eq!(factors::code(secret, factors::step(t59)).unwrap(), "287082");

    let secret = factors::new_secret();
    let now = laravel::time::Timestamp::from_second(1_800_000_000).unwrap();
    let code = factors::code(&secret, factors::step(now)).unwrap();
    let later = laravel::time::Timestamp::from_second(1_800_000_025).unwrap();
    let step = factors::verify(&secret, &code, later, None).expect("code from previous window passes");
    assert!(factors::verify(&secret, &code, now, Some(step)).is_none());
    let stale = laravel::time::Timestamp::from_second(1_800_000_120).unwrap();
    assert!(factors::verify(&secret, &code, stale, None).is_none());

    let codes = factors::recovery_codes();
    let (left, used) = factors::use_recovery_code(&codes, &format!(" {} ", codes[3]));
    assert!(used && left.len() == 9);
    let (_, again) = factors::use_recovery_code(&left, &codes[3]);
    assert!(!again);
}

fn cbor_bytes(bytes: &[u8]) -> Vec<u8> {
    let mut out = Vec::new();
    let len = bytes.len();
    if len < 24 {
        out.push(0x40 | (len as u8));
    } else if len < 256 {
        out.push(0x58);
        out.push(len as u8);
    } else {
        out.push(0x59);
        out.extend_from_slice(&(len as u16).to_be_bytes());
    }
    out.extend_from_slice(bytes);
    out
}

fn cbor_text(text: &str) -> Vec<u8> {
    let mut out = Vec::new();
    let len = text.len();
    assert!(len < 24);
    out.push(0x60 | (len as u8));
    out.extend_from_slice(text.as_bytes());
    out
}

fn cbor_int(n: i64) -> Vec<u8> {
    if n >= 0 {
        assert!(n < 24);
        vec![n as u8]
    } else {
        let v = (-1 - n) as u64;
        assert!(v < 24);
        vec![0x20 | (v as u8)]
    }
}

struct FakeAuthenticator {
    party: factors::Party,
    keypair: EcdsaKeyPair,
    cred_id: Vec<u8>,
    sign_count: u32,
}

impl FakeAuthenticator {
    fn new(party: factors::Party) -> Self {
        let rng = SystemRandom::new();
        let pkcs8 = EcdsaKeyPair::generate_pkcs8(&ECDSA_P256_SHA256_ASN1_SIGNING, &rng).unwrap();
        let keypair = EcdsaKeyPair::from_pkcs8(&ECDSA_P256_SHA256_ASN1_SIGNING, pkcs8.as_ref(), &rng).unwrap();
        let cred_id = factors::random_bytes(16);
        Self {
            party,
            keypair,
            cred_id,
            sign_count: 0,
        }
    }

    fn credential_id(&self) -> String {
        URL_SAFE_NO_PAD.encode(&self.cred_id)
    }

    fn register(&self, challenge: &str) -> factors::Registration {
        let client_data = serde_json::json!({
            "type": "webauthn.create",
            "challenge": challenge,
            "origin": self.party.origin,
        })
        .to_string();

        let pub_bytes = self.keypair.public_key().as_ref();
        assert_eq!(pub_bytes.len(), 65);
        let x = &pub_bytes[1..33];
        let y = &pub_bytes[33..65];

        let mut cose = vec![0xa5];
        cose.extend(cbor_int(1));
        cose.extend(cbor_int(2));
        cose.extend(cbor_int(3));
        cose.extend(cbor_int(-7));
        cose.extend(cbor_int(-1));
        cose.extend(cbor_int(1));
        cose.extend(cbor_int(-2));
        cose.extend(cbor_bytes(x));
        cose.extend(cbor_int(-3));
        cose.extend(cbor_bytes(y));

        let mut auth_data = Vec::new();
        auth_data.extend_from_slice(&Sha256::digest(self.party.id.as_bytes()));
        auth_data.push(0x41);
        auth_data.extend_from_slice(&self.sign_count.to_be_bytes());
        auth_data.extend_from_slice(&[0u8; 16]);
        auth_data.extend_from_slice(&(self.cred_id.len() as u16).to_be_bytes());
        auth_data.extend_from_slice(&self.cred_id);
        auth_data.extend_from_slice(&cose);

        let mut attestation = vec![0xa1];
        attestation.extend(cbor_text("authData"));
        attestation.extend(cbor_bytes(&auth_data));

        factors::Registration {
            client_data_json: URL_SAFE_NO_PAD.encode(client_data.as_bytes()),
            attestation_object: URL_SAFE_NO_PAD.encode(&attestation),
        }
    }

    fn assert_login(&mut self, challenge: &str) -> factors::Assertion {
        self.sign_count += 1;
        let client_data = serde_json::json!({
            "type": "webauthn.get",
            "challenge": challenge,
            "origin": self.party.origin,
        })
        .to_string();

        let mut auth_data = Vec::new();
        auth_data.extend_from_slice(&Sha256::digest(self.party.id.as_bytes()));
        auth_data.push(0x01);
        auth_data.extend_from_slice(&self.sign_count.to_be_bytes());

        let mut signed = auth_data.clone();
        signed.extend_from_slice(&Sha256::digest(client_data.as_bytes()));
        let sig = self.keypair.sign(&SystemRandom::new(), &signed).unwrap();

        factors::Assertion {
            credential_id: self.credential_id(),
            client_data_json: URL_SAFE_NO_PAD.encode(client_data.as_bytes()),
            authenticator_data: URL_SAFE_NO_PAD.encode(&auth_data),
            signature: URL_SAFE_NO_PAD.encode(sig.as_ref()),
        }
    }
}

#[test]
fn passkey_crypto_verifies_registration_and_assertion() {
    let party = factors::Party {
        id: "crm.example.com".to_owned(),
        origin: "https://crm.example.com".to_owned(),
    };
    let mut device = FakeAuthenticator::new(party.clone());
    let reg_challenge = factors::challenge();
    let credential = factors::verify_registration(&party, &reg_challenge, &device.register(&reg_challenge)).unwrap();
    assert_eq!(credential.id, device.credential_id());
    assert_eq!(credential.algorithm, -7);

    let sign_in = factors::challenge();
    device.sign_count = 6;
    let assertion = device.assert_login(&sign_in);
    let count = factors::verify_assertion(&party, &sign_in, &credential, &assertion).unwrap();
    assert_eq!(count, 7);

    let mut replayed = credential.clone();
    replayed.sign_count = 7;
    assert!(factors::verify_assertion(&party, &sign_in, &replayed, &assertion).is_err());

    let evil = factors::Party {
        id: "evil.example".to_owned(),
        origin: party.origin.clone(),
    };
    assert!(factors::verify_assertion(&evil, &sign_in, &credential, &assertion).is_err());
    assert!(factors::verify_registration(&party, &factors::challenge(), &device.register(&reg_challenge)).is_err());
}

#[laravel::test]
async fn two_factor_and_recovery_codes_protect_sign_in(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let account = path(&workspace, "/account");
    let two_factor = path(&workspace, "/account/two-factor");

    app.post(&two_factor)
        .acting_as(&owner)
        .header("referer", &account)
        .await
        .assert_redirect_to(&account);

    let fresh = User::find_or_fail(owner.id).await?;
    let secret = fresh
        .two_factor_secret
        .as_ref()
        .expect("pending secret")
        .as_str()
        .to_owned();
    let code = factors::code(&secret, factors::step(laravel::now().timestamp())).unwrap();

    app.put(&two_factor)
        .acting_as(&owner)
        .header("referer", &account)
        .json(json!({ "code": code }))
        .await
        .assert_redirect_to(&account);

    let enabled = User::find_or_fail(owner.id).await?;
    assert!(enabled.has_two_factor());
    let recovery = enabled
        .two_factor_recovery_codes
        .as_ref()
        .expect("recovery codes")
        .clone();
    assert_eq!(recovery.len(), 10);

    let login = app
        .post("/login")
        .form([("email", owner.email.as_str()), ("password", "password")])
        .await;
    login.assert_redirect_to("/login/two-factor");
    app.get("/workspaces")
        .with_cookies_from(&login)
        .await
        .assert_redirect_to("/login");

    app.post("/login/two-factor")
        .with_cookies_from(&login)
        .header("referer", "/login/two-factor")
        .json(json!({ "code": "000000" }))
        .await
        .assert_invalid(&["code"]);

    app.post("/login/two-factor")
        .with_cookies_from(&login)
        .header("referer", "/login/two-factor")
        .json(json!({ "recovery_code": recovery[0] }))
        .await
        .assert_authenticated_as(&owner);

    let after = User::find_or_fail(owner.id).await?;
    assert_eq!(after.two_factor_recovery_codes.as_ref().unwrap().len(), 9);

    app.delete(&two_factor)
        .acting_as(&owner)
        .header("referer", &account)
        .json(json!({ "code": "000000" }))
        .await
        .assert_invalid(&["code"]);

    app.delete(&two_factor)
        .acting_as(&owner)
        .header("referer", &account)
        .json(json!({ "code": code }))
        .await
        .assert_redirect_to(&account);
    assert!(!User::find_or_fail(owner.id).await?.has_two_factor());
    Ok(())
}

#[laravel::test]
async fn passkey_registers_and_signs_in_without_a_password(app: Application) -> laravel::Result<()> {
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let (other, _) = owner_with_workspace("Other").await?;
    let party = factors::Party::for_url(&laravel::config().app.url).unwrap();
    let mut device = FakeAuthenticator::new(party);
    let account = path(&workspace, "/account");

    let opts = app
        .post(path(&workspace, "/account/passkeys/options"))
        .acting_as(&owner)
        .await;
    opts.assert_ok();
    let reg_challenge = opts.json()["challenge"].as_str().unwrap().to_owned();
    let reg = device.register(&reg_challenge);

    app.post(path(&workspace, "/account/passkeys"))
        .acting_as(&owner)
        .with_cookies_from(&opts)
        .header("referer", &account)
        .json(json!({
            "name": "MacBook",
            "client_data_json": reg.client_data_json,
            "attestation_object": reg.attestation_object,
        }))
        .await
        .assert_redirect_to(&account);

    let passkey = Passkey::query()
        .filter(Passkey::user_id.eq(owner.id))
        .first_or_fail()
        .await?;

    let login_opts = app.post("/login/passkey/options").await;
    login_opts.assert_ok();
    let sign_challenge = login_opts.json()["challenge"].as_str().unwrap().to_owned();
    let assertion = device.assert_login(&sign_challenge);

    let signed_in = app
        .post("/login/passkey")
        .with_cookies_from(&login_opts)
        .json(&assertion)
        .await;
    signed_in.assert_ok().assert_authenticated_as(&owner);

    app.delete(path(&workspace, &format!("/account/passkeys/{}", passkey.id)))
        .acting_as(&other)
        .await
        .assert_not_found();
    app.delete(path(&workspace, &format!("/account/passkeys/{}", passkey.id)))
        .acting_as(&owner)
        .header("referer", &account)
        .await
        .assert_redirect_to(&account);
    assert_eq!(Passkey::query().filter(Passkey::user_id.eq(owner.id)).count().await?, 0);
    Ok(())
}

#[laravel::test]
async fn deleting_your_account_removes_you_from_every_workspace(app: Application) -> laravel::Result<()> {
    let mail = mail::fake();
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let seller = member_of(&workspace, Role::Member).await?;
    let theirs = deal(&workspace, &seller, "Payroll", 1_000, None).await?;
    let account = path(&workspace, "/account");

    app.delete(&account)
        .acting_as(&owner)
        .header("referer", &account)
        .json(json!({ "confirm": "DELETE" }))
        .await
        .assert_invalid(&["confirm"]);

    create!(Passkey {
        user_id: seller.id,
        name: "Phone",
        credential_id: "cred-1",
        public_key: "key-1",
        algorithm: -7,
    })
    .await?;

    app.delete(&account)
        .acting_as(&seller)
        .header("referer", &account)
        .json(json!({ "confirm": "delete" }))
        .await
        .assert_invalid(&["confirm"]);
    app.delete(&account)
        .acting_as(&seller)
        .header("referer", &account)
        .json(json!({ "confirm": "DELETE" }))
        .await
        .assert_redirect_to("/login");

    mail.assert_queued_where::<AccountDeletedEmail>(|email| email.has_to(seller.email.as_str()));
    let retired = User::find_or_fail(seller.id).await?;
    assert!(retired.retired_at.is_some());
    assert_eq!(retired.name, "Deleted user");
    assert!(retired.password.is_none());
    assert_eq!(
        Passkey::query().filter(Passkey::user_id.eq(seller.id)).count().await?,
        0
    );

    let handed = reload(&workspace, async || Deal::find_or_fail(theirs.id).await).await?;
    assert_eq!(handed.owner_id, owner.id);
    Ok(())
}

#[laravel::test]
async fn phone_normalization_sessions_and_avatar_isolation_work(app: Application) -> laravel::Result<()> {
    let _disk = storage::fake("local")?;
    let (owner, workspace) = owner_with_workspace("Acme").await?;
    let colleague = member_of(&workspace, Role::Member).await?;
    let (stranger, _) = owner_with_workspace("Globex").await?;
    let account = path(&workspace, "/account");

    app.put(&account)
        .acting_as(&owner)
        .header("referer", &account)
        .json(json!({ "name": owner.name, "phone": "0712 345 678" }))
        .await
        .assert_invalid(&["phone"]);
    app.put(&account)
        .acting_as(&owner)
        .header("referer", &account)
        .json(json!({ "name": owner.name, "phone": "+254 (712) 345-678" }))
        .await
        .assert_redirect_to(&account);
    assert_eq!(
        User::find_or_fail(owner.id).await?.phone.as_deref(),
        Some("+254712345678")
    );

    let session_id = "other-device-session";
    let user_id = owner.id;
    let now = laravel::now().timestamp();
    db::query!(
        "INSERT INTO sessions (id, user_id, payload, last_activity) VALUES ({session_id}, {user_id}, 'data', {now})"
    )
    .statement()
    .await?;
    app.delete(path(&workspace, &format!("/account/sessions/{session_id}")))
        .acting_as(&owner)
        .header("referer", &account)
        .await
        .assert_redirect_to(&account);
    let left = db::query!("SELECT COUNT(*) FROM sessions WHERE id = {session_id}")
        .scalar::<i64>()
        .await?
        .unwrap_or(0);
    assert_eq!(left, 0);

    let photo_url = path(&workspace, &format!("/avatars/{}", owner.id));
    app.get(&photo_url).acting_as(&owner).await.assert_not_found();

    let png = [
        0x89u8, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52, 0x00, 0x00,
        0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4, 0x89, 0x00, 0x00, 0x00,
        0x0A, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00, 0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D,
        0xB4, 0x00, 0x00, 0x00, 0x00, 0x49, 0x45, 0x4E, 0x44, 0xAE, 0x42, 0x60, 0x82,
    ];
    app.post(path(&workspace, "/account/avatar"))
        .acting_as(&owner)
        .header("referer", &account)
        .attach("photo", Upload::from_data(png.to_vec(), "me.png"))
        .await
        .assert_redirect_to(&account);

    app.get(&photo_url).acting_as(&owner).await.assert_ok();
    app.get(&photo_url).acting_as(&colleague).await.assert_ok();
    app.get(&photo_url).acting_as(&stranger).await.assert_not_found();

    app.delete(path(&workspace, "/account/avatar"))
        .acting_as(&owner)
        .header("referer", &account)
        .await
        .assert_redirect_to(&account);
    app.get(&photo_url).acting_as(&colleague).await.assert_not_found();
    Ok(())
}
