package domain

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"strings"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// What a phone may send of a picture inside a delivery, as a data URL. The app
// makes its photos 800×600 first; these leave room for older ones.
const (
	maxSignatureBytes = 512 << 10
	maxPhotoBytes     = 4 << 20
)

// maxSide is the most pixels a side that a picture may have. Decoding one takes
// room for every pixel, so that a small file claiming a huge size (a blank
// 8000×8000 PNG is a few kilobytes) would take gigabytes. A phone camera's photo is
// about 4000 a side.
const maxSide = 4096

// What pictures are made to fit before they are kept.
const (
	photoWidth, photoHeight         = 800, 600
	signatureWidth, signatureHeight = 400, 200
	// photoQuality is the JPEG's. A photo of that size is then at most 350 KB,
	// whatever it shows.
	photoQuality = 70
)

var (
	errUnreadable = apperror.Invalid("photos", "A photo or the signature could not be read.")
	errTooLarge   = apperror.Invalid("photos",
		"A photo or the signature is too large. Take the photo again, or at a lower resolution.")
)

// Picture is a picture of a delivery, ready to be stored.
type Picture struct {
	Kind    string
	Content []byte
}

// Pictures are a signature and photos that came inside a delivery as data URLs, the
// signature first, each made to fit. A photo that is empty is left out.
func Pictures(signature string, photos []string) ([]Picture, error) {
	if signature == "" {
		return nil, apperror.Invalid("signature", "The recipient's signature is required.")
	}
	if len(signature) > maxSignatureBytes {
		return nil, errUnreadable
	}
	if len(photos) > MaxPhotos {
		return nil, apperror.Invalid("photos", fmt.Sprintf("Attach at most %d photos.", MaxPhotos))
	}
	signed, err := signatureOf(signature)
	if err != nil {
		return nil, err
	}
	pictures := []Picture{{Kind: KindSignature, Content: signed}}
	for _, sent := range photos {
		if sent == "" {
			continue
		}
		photo, err := photoOf(sent)
		if err != nil {
			return nil, err
		}
		pictures = append(pictures, Picture{Kind: KindPhoto, Content: photo})
	}
	return pictures, nil
}

// signatureOf is a signature as a PNG. An SVG can carry scripts and links, and would
// be served from the dashboard's own address, so that isn't one.
func signatureOf(sent string) ([]byte, error) {
	if strings.HasPrefix(sent, "data:image/svg+xml") {
		return nil, errUnreadable
	}
	drawn, err := read(sent)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := png.Encode(&out, fit(drawn, signatureWidth, signatureHeight)); err != nil {
		return nil, fmt.Errorf("encode a signature: %w", err)
	}
	return out.Bytes(), nil
}

// photoOf is a photo as a JPEG.
func photoOf(sent string) ([]byte, error) {
	if len(sent) > maxPhotoBytes {
		return nil, errUnreadable
	}
	taken, err := read(sent)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	err = jpeg.Encode(&out, fit(taken, photoWidth, photoHeight), &jpeg.Options{Quality: photoQuality})
	if err != nil {
		return nil, fmt.Errorf("encode a photo: %w", err)
	}
	return out.Bytes(), nil
}

// read decodes a picture sent as a data URL, or as its base64 alone.
func read(sent string) (image.Image, error) {
	if strings.HasPrefix(sent, "data:image/") {
		if _, data, found := strings.Cut(sent, ","); found {
			sent = data
		}
	}
	file, err := base64.StdEncoding.DecodeString(sent)
	if err != nil {
		if file, err = base64.RawStdEncoding.DecodeString(sent); err != nil {
			return nil, errUnreadable
		}
	}
	// Its size first, which the header alone says.
	header, _, err := image.DecodeConfig(bytes.NewReader(file))
	if err != nil {
		return nil, errUnreadable
	}
	if header.Width > maxSide || header.Height > maxSide {
		return nil, errTooLarge
	}
	decoded, _, err := image.Decode(bytes.NewReader(file))
	if err != nil {
		return nil, errUnreadable
	}
	return decoded, nil
}

// fit makes a picture no wider and no higher than this, in its own proportions. One
// that fits already stays as it is.
func fit(img image.Image, width, height int) image.Image {
	from := img.Bounds()
	if from.Dx() <= width && from.Dy() <= height {
		return img
	}
	scale := min(float64(width)/float64(from.Dx()), float64(height)/float64(from.Dy()))
	small := image.NewRGBA(image.Rect(0, 0, int(float64(from.Dx())*scale), int(float64(from.Dy())*scale)))
	for y := range small.Bounds().Dy() {
		for x := range small.Bounds().Dx() {
			small.Set(x, y, img.At(from.Min.X+int(float64(x)/scale), from.Min.Y+int(float64(y)/scale)))
		}
	}
	return small
}
