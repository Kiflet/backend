package app

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/audit"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/integrations/domain"
	"github.com/kiflet/backend/internal/modules/integrations/store"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/pkg/logger"
)

// Keys are the public API's.
type Keys struct{ KeysDeps }

// KeysDeps are what Keys needs of the rest of the app.
type KeysDeps struct {
	DB        db
	Companies companies
	Audit     auditLog
	Log       *slog.Logger
	// SupportEmail is where a suspended company writes to.
	SupportEmail string
}

// NewKeys makes Keys.
func NewKeys(d KeysDeps) *Keys { return &Keys{d} }

// List is a company's keys, those that work first.
func (k *Keys) List(ctx context.Context, tenantID uuid.UUID) ([]domain.Key, error) {
	rows, err := store.New(k.DB).ListKeys(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("a company's API keys: %w", err)
	}
	out := make([]domain.Key, len(rows))
	for i, r := range rows {
		out[i] = keyOf(r)
	}
	return out, nil
}

// Create makes a key with a name, and is the key itself, which can't be read again.
func (k *Keys) Create(ctx context.Context, by identity.Actor, name string) (string, domain.Key, error) {
	if !by.CanManageCompany() {
		return "", domain.Key{}, identity.ErrNotAllowed
	}
	name, err := domain.KeyName(name)
	if err != nil {
		return "", domain.Key{}, err
	}
	var made domain.Key
	secret := domain.NewKey()
	err = k.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		// The company is held, so that requests sent together can't all pass the count.
		if _, err := k.Companies.Hold(ctx, tx, by.TenantID); err != nil {
			return err
		}
		q := store.New(tx)
		working, err := q.CountWorkingKeys(ctx, by.TenantID)
		if err != nil {
			return fmt.Errorf("count a company's API keys: %w", err)
		}
		if working >= domain.MostKeys {
			return domain.ErrTooManyKeys
		}
		row, err := q.CreateKey(ctx, store.CreateKeyParams{
			TenantID: by.TenantID, Name: name, Prefix: domain.PrefixOf(secret), KeyHash: domain.HashOf(secret),
			CreatedBy: database.OrNull(by.UserID),
		})
		if err != nil {
			return fmt.Errorf("make an API key: %w", err)
		}
		made = keyOf(row)
		k.Audit.Write(ctx, tx, audit.Entry{
			Action: "api_key_created", EntityType: onKey, EntityID: made.ID, NewValue: named(made),
		}.By(by))
		return nil
	})
	if err != nil {
		return "", domain.Key{}, err
	}
	return secret, made, nil
}

// Revoke stops a key working, at once and for good.
func (k *Keys) Revoke(ctx context.Context, by identity.Actor, id uuid.UUID) error {
	if !by.CanManageCompany() {
		return identity.ErrNotAllowed
	}
	return k.DB.InTx(ctx, func(ctx context.Context, tx *database.Tx) error {
		row, err := store.New(tx).RevokeKey(ctx, store.RevokeKeyParams{ID: id, TenantID: by.TenantID})
		if err := found(err, domain.ErrNoKey, "revoke an API key"); err != nil {
			return err
		}
		k.Audit.Write(ctx, tx, audit.Entry{
			Action: "api_key_revoked", EntityType: onKey, EntityID: id, OldValue: named(keyOf(row)),
		}.By(by))
		return nil
	})
}

// Authenticate is who a request with this key acts as. Its name is the key's, so that a
// load's history says which of the company's systems did what.
func (k *Keys) Authenticate(ctx context.Context, key string, from identity.ClientInfo) (identity.Actor, error) {
	if !domain.MayBeKey(key) {
		return identity.Actor{}, domain.ErrBadKey
	}
	q := store.New(k.DB)
	row, err := q.FindKey(ctx, domain.HashOf(key))
	if err := found(err, domain.ErrBadKey, "find an API key"); err != nil {
		return identity.Actor{}, err
	}
	if !row.TenantActive {
		return identity.Actor{}, identity.Suspended(k.SupportEmail)
	}
	if err := q.TouchKey(ctx, row.ID); err != nil {
		k.Log.WarnContext(ctx, "record an API key's use", logger.Err(err))
	}
	return identity.Actor{
		TenantID: row.TenantID, KeyID: row.ID, Name: "API: " + row.Name, Source: identity.SourceAPI,
		IP: from.IP, UserAgent: from.UserAgent,
	}, nil
}

func keyOf(r store.ApiKey) domain.Key {
	return domain.Key{
		ID: r.ID, Name: r.Name, Prefix: r.Prefix,
		CreatedAt: r.CreatedAt, LastUsedAt: r.LastUsedAt, RevokedAt: r.RevokedAt,
	}
}

// named is what the audit log keeps of a key.
func named(k domain.Key) map[string]string {
	return map[string]string{"name": k.Name, "prefix": k.Prefix}
}
