package domain

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
)

// drawn is a picture of so many pixels, each unlike the next, so that it doesn't get
// small as a file. Sent, it is a data URL of a PNG.
func drawn(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rng := rand.New(rand.NewPCG(1, 2))
	for y := range h {
		for x := range w {
			img.Set(x, y, color.RGBA{R: uint8(rng.Uint32()), G: uint8(x), B: uint8(y), A: 255})
		}
	}
	return img
}

func sent(t *testing.T, img image.Image) string {
	t.Helper()
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(out.Bytes())
}

// blank is a valid one-bit PNG of so many pixels, written without holding them in
// memory: a few kilobytes, however large.
func blank(t *testing.T, w, h int) string {
	t.Helper()
	var out bytes.Buffer
	out.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(kind string, data []byte) {
		out.Write(binary.BigEndian.AppendUint32(nil, uint32(len(data))))
		out.WriteString(kind)
		out.Write(data)
		out.Write(binary.BigEndian.AppendUint32(nil, crc32.ChecksumIEEE(append([]byte(kind), data...))))
	}
	header := binary.BigEndian.AppendUint32(nil, uint32(w))
	header = binary.BigEndian.AppendUint32(header, uint32(h))
	chunk("IHDR", append(header, 1, 0, 0, 0, 0)) // one bit, greyscale
	var pixels bytes.Buffer
	z := zlib.NewWriter(&pixels)
	row := make([]byte, 1+(w+7)/8) // a filter byte, then the pixels
	for range h {
		if _, err := z.Write(row); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	chunk("IDAT", pixels.Bytes())
	chunk("IEND", nil)
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(out.Bytes())
}

func TestPictures(t *testing.T) {
	small := sent(t, drawn(40, 30))
	_, bare, _ := strings.Cut(small, ",")
	if _, err := Pictures(small, slices.Repeat([]string{small}, MaxPhotos+1)); err == nil {
		t.Error("it takes more photos than a delivery has")
	}
	got, err := Pictures(sent(t, drawn(1000, 250)), []string{small, "", sent(t, drawn(1200, 1200))})
	if err != nil || len(got) != 3 {
		t.Fatalf("%d pictures, %v: want the signature and two photos", len(got), err)
	}
	// Each fits, in its own proportions, and is of its kind's type.
	for i, want := range []struct {
		kind, format string
		size         image.Point
	}{
		{KindSignature, "png", image.Pt(400, 100)}, {KindPhoto, "jpeg", image.Pt(40, 30)}, {KindPhoto, "jpeg", image.Pt(600, 600)},
	} {
		img, format, err := image.DecodeConfig(bytes.NewReader(got[i].Content))
		if err != nil || got[i].Kind != want.kind || format != want.format || image.Pt(img.Width, img.Height) != want.size {
			t.Errorf("picture %d is a %s, a %s of %d×%d (%v); want %+v", i, got[i].Kind, format, img.Width, img.Height, err, want)
		}
	}
	// The base64 alone, with its padding or without.
	for name, s := range map[string]string{"alone": bare, "without padding": strings.TrimRight(bare, "=")} {
		if _, err := Pictures(s, nil); err != nil {
			t.Errorf("the base64 %s: %v", name, err)
		}
	}
}

// A blank 8000×8000 PNG is a few kilobytes, and would take 256 MB once decoded.
func TestPicturesTooLargeToDecode(t *testing.T) {
	ok := blank(t, 300, 100)
	if _, err := Pictures(ok, []string{blank(t, maxSide, maxSide)}); err != nil {
		t.Errorf("as large as there may be: %v", err)
	}
	for _, size := range [][2]int{{8000, 8000}, {maxSide + 1, 1}, {1, maxSide + 1}} {
		huge := blank(t, size[0], size[1])
		if len(huge) > maxSignatureBytes {
			t.Fatalf("%v: refused for its bytes, not its pixels", size)
		}
		if _, err := Pictures(huge, nil); !errors.Is(err, errTooLarge) {
			t.Errorf("a signature of %v: %v", size, err)
		}
		if _, err := Pictures(ok, []string{huge}); !errors.Is(err, errTooLarge) {
			t.Errorf("a photo of %v: %v", size, err)
		}
	}
}

func TestPicturesUnreadable(t *testing.T) {
	ok := sent(t, drawn(4, 4))
	b64 := func(s string) string { return "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte(s)) }
	cut := func(s string) string { return s[:len(s)-40] }
	// An SVG can carry a script, and would be served from the dashboard's address.
	svg := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`))
	for name, picture := range map[string]string{
		"not base64": "data:image/png;base64,!!", "words": b64("a photo of a truck"), "nothing": "data:image/png;base64,",
		"half a file": cut(sent(t, drawn(64, 64))), "an SVG": svg, "an SVG as it is": "data:image/svg+xml,<svg></svg>",
	} {
		if _, err := Pictures(picture, nil); !errors.Is(err, errUnreadable) {
			t.Errorf("a signature, %s: %v", name, err)
		}
		if _, err := Pictures(ok, []string{ok, picture}); !errors.Is(err, errUnreadable) {
			t.Errorf("a photo, %s: %v", name, err)
		}
	}
	if _, err := Pictures(strings.Repeat("A", maxSignatureBytes+1), nil); !errors.Is(err, errUnreadable) {
		t.Errorf("a signature of too many bytes: %v", err)
	}
	if _, err := Pictures(ok, []string{strings.Repeat("A", maxPhotoBytes+1)}); !errors.Is(err, errUnreadable) {
		t.Errorf("a photo of too many bytes: %v", err)
	}
	if _, err := Pictures("", []string{ok}); err == nil || !strings.Contains(err.Error(), "signature is required") {
		t.Errorf("no signature: %v", err)
	}
}

// Colours at random, in blocks of the size that JPEG keeps colours in, are about
// the most that a photo's file can hold.
func TestPhotoOfTheMostBytes(t *testing.T) {
	noise := image.NewRGBA(image.Rect(0, 0, photoWidth, photoHeight))
	rng := rand.New(rand.NewPCG(3, 4))
	for y := 0; y < photoHeight; y += 2 {
		for x := 0; x < photoWidth; x += 2 {
			c := color.RGBA{R: 255 * uint8(rng.IntN(2)), G: 255 * uint8(rng.IntN(2)), B: 255 * uint8(rng.IntN(2)), A: 255}
			for _, p := range [][2]int{{0, 0}, {1, 0}, {0, 1}, {1, 1}} {
				noise.Set(x+p[0], y+p[1], c)
			}
		}
	}
	got, err := Pictures(sent(t, drawn(4, 4)), []string{sent(t, noise)})
	if err != nil || len(got[1].Content) > 350<<10 {
		t.Errorf("it has %d bytes, %v; want at most 350 KB", len(got[1].Content), err)
	}
}
