package tests

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"testing"
	"uuid"

	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"

	"app/actions"
	"app/database/factories"
	"app/factors"
	"app/models"
	"app/tenancy"
)

func OwnerWithWorkspace(t testing.TB, client *laraveltest.Client, name string) (models.User, models.Workspace) {
	t.Helper()

	user := client.Create(factories.User)
	workspace, err := actions.CreateWorkspace(client.Context(), user, name, "KES")
	if err != nil {
		t.Fatal(err)
	}

	return user, workspace
}

func MemberOf(t testing.TB, client *laraveltest.Client, workspace models.Workspace, role models.Role) models.User {
	t.Helper()

	user := client.Create(factories.User)
	Scoped(t, client, workspace, func(ctx context.Context) (models.Membership, error) {
		membership := models.Membership{WorkspaceID: workspace.ID, UserID: user.ID, Role: role}

		return membership, model.Create(ctx, &membership)
	})

	return user
}

func Path(_ models.Workspace, rest string) string {
	if rest == "" {
		return "/"
	}

	return rest
}

func Stages(t testing.TB, client *laraveltest.Client, workspace models.Workspace) []models.PipelineStage {
	t.Helper()

	return Scoped(t, client, workspace, func(ctx context.Context) ([]models.PipelineStage, error) {
		return model.Query[models.PipelineStage]().
			WhereEq("workspace_id", workspace.ID).
			OrderBy("position").
			OrderBy("id").
			Get(ctx)
	})
}

func Deal(t testing.TB, client *laraveltest.Client, workspace models.Workspace, owner models.User, title string, valueMinor int64, partnerID *uuid.UUID) models.Deal {
	t.Helper()

	stage := Stages(t, client, workspace)[0]

	return Scoped(t, client, workspace, func(ctx context.Context) (models.Deal, error) {
		deal := models.Deal{
			WorkspaceID:     workspace.ID,
			PipelineID:      stage.PipelineID,
			PipelineStageID: stage.ID,
			Title:           title,
			OwnerID:         owner.ID,
			ValueMinor:      valueMinor,
			Currency:        "KES",
			PartnerID:       partnerID,
			StageEnteredAt:  date.Now(ctx),
		}
		if err := model.Create(ctx, &deal); err != nil {
			return deal, err
		}

		return deal, actions.RecordOpening(ctx, deal, owner.ID)
	})
}

func EnablePartners(t testing.TB, client *laraveltest.Client, workspace models.Workspace) {
	t.Helper()

	if _, err := db.Exec(tenancy.Without(client.Context()), "UPDATE workspaces SET partners_enabled = true WHERE id = ?", workspace.ID); err != nil {
		t.Fatal(err)
	}
}

func Partner(t testing.TB, client *laraveltest.Client, workspace models.Workspace, name string, commissionBps int32) models.Partner {
	t.Helper()
	EnablePartners(t, client, workspace)

	return Scoped(t, client, workspace, func(ctx context.Context) (models.Partner, error) {
		partner := models.Partner{
			WorkspaceID:   workspace.ID,
			Name:          name,
			Status:        models.PartnerActive,
			CommissionBps: commissionBps,
		}

		return partner, model.Create(ctx, &partner)
	})
}

func Product(t testing.TB, client *laraveltest.Client, workspace models.Workspace, code string, priceMinor int64) models.Product {
	t.Helper()

	return Scoped(t, client, workspace, func(ctx context.Context) (models.Product, error) {
		product := models.Product{
			WorkspaceID:   workspace.ID,
			Name:          "Product " + code,
			Code:          code,
			PriceMinor:    priceMinor,
			Currency:      "KES",
			BillingPeriod: models.BillingMonthly,
		}

		return product, model.Create(ctx, &product)
	})
}

func Organization(t testing.TB, client *laraveltest.Client, workspace models.Workspace, name string) models.Organization {
	t.Helper()

	return Scoped(t, client, workspace, func(ctx context.Context) (models.Organization, error) {
		organization := models.Organization{WorkspaceID: workspace.ID, Name: name}

		return organization, model.Create(ctx, &organization)
	})
}

func Scoped[T any](t testing.TB, client *laraveltest.Client, workspace models.Workspace, work func(ctx context.Context) (T, error)) T {
	t.Helper()

	result, err := tenancy.RunValue(client.Context(), workspace.ID, work)
	if err != nil {
		t.Fatal(err)
	}

	return result
}

func Contact(t testing.TB, client *laraveltest.Client, workspace models.Workspace, firstName string, email *string) models.Contact {
	t.Helper()

	return Scoped(t, client, workspace, func(ctx context.Context) (models.Contact, error) {
		contact := models.Contact{WorkspaceID: workspace.ID, FirstName: firstName, Email: email}

		return contact, model.Create(ctx, &contact)
	})
}

func Events(t testing.TB, client *laraveltest.Client, workspace models.Workspace, recordID uuid.UUID) []models.RecordEvent {
	t.Helper()

	return Scoped(t, client, workspace, func(ctx context.Context) ([]models.RecordEvent, error) {
		return model.Query[models.RecordEvent]().
			With("changes").
			WhereEq("workspace_id", workspace.ID).
			WhereEq("record_id", recordID).
			OrderBy("occurred_at").
			OrderBy("id").
			Get(ctx)
	})
}

type Authenticator struct {
	Party     factors.Party
	SignCount uint32
	key       *ecdsa.PrivateKey
	id        []byte
}

func NewAuthenticator(t testing.TB, party factors.Party) *Authenticator {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	return &Authenticator{Party: party, key: key, id: []byte(uuid.New().String())}
}

func (a *Authenticator) CredentialID() string {
	return base64.RawURLEncoding.EncodeToString(a.id)
}

func (a *Authenticator) Register(challenge string) factors.Registration {
	public, _ := a.key.PublicKey.Bytes()
	coseKey := cborMap(
		[2]any{int64(1), int64(2)}, [2]any{int64(3), int64(-7)}, [2]any{int64(-1), int64(1)},
		[2]any{int64(-2), public[1:33]}, [2]any{int64(-3), public[33:]},
	)
	attested := binary.BigEndian.AppendUint16(make([]byte, 16), uint16(len(a.id)))
	attested = append(append(attested, a.id...), coseKey...)
	object := cborMap([2]any{"fmt", "none"}, [2]any{"attStmt", cborEmptyMap{}}, [2]any{"authData", a.authData(0x41, attested)})

	return factors.Registration{
		ClientDataJSON:    a.clientData("webauthn.create", challenge),
		AttestationObject: base64.RawURLEncoding.EncodeToString(object),
	}
}

func (a *Authenticator) Assert(challenge string) factors.Assertion {
	a.SignCount++
	data := a.authData(0x05, nil)
	client := a.clientData("webauthn.get", challenge)
	rawClient, _ := base64.RawURLEncoding.DecodeString(client)
	clientHash := sha256.Sum256(rawClient)
	digest := sha256.Sum256(append(bytes.Clone(data), clientHash[:]...))
	signature, _ := ecdsa.SignASN1(rand.Reader, a.key, digest[:])

	return factors.Assertion{
		CredentialID:      a.CredentialID(),
		ClientDataJSON:    client,
		AuthenticatorData: base64.RawURLEncoding.EncodeToString(data),
		Signature:         base64.RawURLEncoding.EncodeToString(signature),
	}
}

func (a *Authenticator) clientData(kind, challenge string) string {
	raw, _ := json.Marshal(map[string]string{"type": kind, "challenge": challenge, "origin": a.Party.Origin})

	return base64.RawURLEncoding.EncodeToString(raw)
}

func (a *Authenticator) authData(flags byte, attested []byte) []byte {
	party := sha256.Sum256([]byte(a.Party.ID))
	data := binary.BigEndian.AppendUint32(append(party[:], flags), a.SignCount)

	return append(data, attested...)
}

type cborEmptyMap struct{}

func cborHead(major byte, length int) []byte {
	switch {
	case length < 24:
		return []byte{major<<5 | byte(length)}
	case length < 256:
		return []byte{major<<5 | 24, byte(length)}
	default:
		return []byte{major<<5 | 25, byte(length >> 8), byte(length)}
	}
}

func cborItem(value any) []byte {
	switch typed := value.(type) {
	case int64:
		if typed >= 0 {
			return cborHead(0, int(typed))
		}
		return cborHead(1, int(-1-typed))
	case string:
		return append(cborHead(3, len(typed)), typed...)
	case []byte:
		return append(cborHead(2, len(typed)), typed...)
	case cborEmptyMap:
		return cborHead(5, 0)
	}

	return nil
}

func cborMap(pairs ...[2]any) []byte {
	out := cborHead(5, len(pairs))
	for _, pair := range pairs {
		out = append(out, cborItem(pair[0])...)
		out = append(out, cborItem(pair[1])...)
	}

	return out
}
