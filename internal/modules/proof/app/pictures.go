package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/driversync"
	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/proof/domain"
	"github.com/kiflet/backend/internal/modules/proof/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
	"github.com/kiflet/backend/internal/platform/geo"
	"github.com/kiflet/backend/pkg/logger"
)

// picture is a picture of a delivery that is in storage.
type picture struct {
	kind        string
	key         string
	contentType string
	size        int64
	md5         string
	takenAt     *time.Time
	at          *domain.Place
	// ours says that we stored it, out of the delivery, and that it goes if the
	// delivery isn't kept. One that the app uploaded stays.
	ours bool
}

// pictures are a delivery's, each in storage: the signature first, then the photos.
func (p *Proofs) pictures(ctx context.Context, by identity.Actor, said domain.Recorded) ([]picture, error) {
	if said.SignatureFile != nil || len(said.PhotoFiles) > 0 {
		return p.uploaded(ctx, by, said)
	}
	sent, err := domain.Pictures(said.Signature, said.Photos)
	if err != nil {
		return nil, err
	}
	return p.keepPictures(ctx, said.Load, sent)
}

// keepPictures stores the pictures that came inside a delivery: all of them, or
// none.
func (p *Proofs) keepPictures(ctx context.Context, load uuid.UUID, sent []domain.Picture) ([]picture, error) {
	kept := make([]picture, 0, len(sent))
	for i, s := range sent {
		contentType, extension := domain.TypeOf(s.Kind)
		name := s.Kind
		if s.Kind == domain.KindPhoto {
			name = fmt.Sprintf("%s_%d", s.Kind, i)
		}
		key := p.keyFor(load, name, extension)
		if _, err := p.files.Upload(ctx, key, bytes.NewReader(s.Content), contentType); err != nil {
			p.forget(ctx, kept)
			return nil, fmt.Errorf("store a %s of a delivery: %w", s.Kind, err)
		}
		kept = append(kept, picture{
			kind: s.Kind, key: key, contentType: contentType,
			size: int64(len(s.Content)), md5: digestOf(s.Content), ours: true,
		})
	}
	return kept, nil
}

// keyFor names a new file of a load's delivery. A load can have more than one proof,
// one held for review beside the accepted one, so that names must differ even within
// a second.
func (p *Proofs) keyFor(load uuid.UUID, name, extension string) string {
	apart := make([]byte, 4)
	rand.Read(apart)
	return fmt.Sprintf("pod/%s/%s_%s_%s%s",
		load, name, p.now().UTC().Format("20060102_150405"), hex.EncodeToString(apart), extension)
}

// forget deletes those pictures that we stored, of a delivery that isn't kept. One
// left behind takes room and harms nothing.
func (p *Proofs) forget(ctx context.Context, pictures []picture) {
	for _, pic := range pictures {
		if !pic.ours {
			continue
		}
		if err := p.files.Delete(context.WithoutCancel(ctx), pic.key); err != nil {
			p.log.WarnContext(ctx, "a refused delivery's picture could not be deleted",
				logger.Err(err), slog.String("key", pic.key))
		}
	}
}

// errFilesMissing is a delivery that names files not yet in storage.
var errFilesMissing = &apperror.Error{
	Kind: apperror.KindConflict, Code: driversync.RefusedFilesMissing,
	Message: "The photos haven't reached the server yet. They will be sent again.",
}

// uploaded are a delivery's pictures that the app uploaded, found by their keys: the
// driver's own, of the kind named, and in storage.
func (p *Proofs) uploaded(ctx context.Context, by identity.Actor, said domain.Recorded) ([]picture, error) {
	if said.Signature != "" || len(said.Photos) > 0 {
		return nil, apperror.Invalid("signature_file", "Send a delivery's files by key or inline, not both.")
	}
	if said.SignatureFile == nil {
		return nil, apperror.Invalid("signature_file", "The recipient's signature is required.")
	}
	if len(said.PhotoFiles) > domain.MaxPhotos {
		return nil, apperror.Invalid("photo_files",
			fmt.Sprintf("A delivery has at most %d photos.", domain.MaxPhotos))
	}
	signature, err := p.uploadedPicture(ctx, by, domain.KindSignature, *said.SignatureFile)
	if err != nil {
		return nil, err
	}
	found := []picture{signature}
	for _, named := range said.PhotoFiles {
		photo, err := p.uploadedPicture(ctx, by, domain.KindPhoto, named)
		if err != nil {
			return nil, err
		}
		found = append(found, photo)
	}
	return found, nil
}

func (p *Proofs) uploadedPicture(
	ctx context.Context, by identity.Actor, kind string, named domain.Named,
) (picture, error) {
	file, err := p.uploads.find(ctx, by, kind, named.Key)
	if errors.Is(err, errNotStored) {
		return picture{}, errFilesMissing
	}
	if err != nil {
		return picture{}, err
	}
	found := picture{
		kind: kind, key: file.StorageKey, contentType: file.ContentType, size: file.SizeBytes, md5: file.Md5,
	}
	if named.TakenAt != nil && !named.TakenAt.After(p.now()) {
		found.takenAt = database.OrNull(*named.TakenAt)
	}
	if named.Lat != nil && named.Lng != nil && geo.Valid(*named.Lat, *named.Lng) {
		found.at = &domain.Place{Lat: *named.Lat, Lng: *named.Lng}
	}
	return found, nil
}

// typeOf is what a kept picture is. Signatures were once drawn as SVG, and those are
// kept as PNG in the table, which came later (migration 20261120000500).
func typeOf(kept store.GetPictureRow) string {
	if strings.EqualFold(path.Ext(kept.StorageKey), ".svg") {
		return "image/svg+xml"
	}
	return kept.ContentType
}
