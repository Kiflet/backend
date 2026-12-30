package domain

import (
	"fmt"
	"regexp"

	"github.com/kiflet/backend/internal/platform/apperror"
)

// What a picture of a delivery is.
const (
	KindSignature = "signature"
	KindPhoto     = "photo"
)

// MaxSize is the largest file taken: a photo is about 150 KB at the app's
// settings (driversync/domain.ToWorkBy), a signature less.
const MaxSize = 5 << 20

// MaxFiles is the most files that one request prepares: a signature and the
// photos of a delivery, with room for a second.
const MaxFiles = 10

// File is one that a driver's app is about to upload.
type File struct {
	Kind string
	Size int64
	// MD5 is its digest, in lowercase hex.
	MD5 string
}

var digest = regexp.MustCompile(`^[0-9a-f]{32}$`)

// CheckFiles names everything that is wrong with the files asked about.
func CheckFiles(files []File) error {
	var wrong apperror.Problems
	if len(files) == 0 {
		wrong.Add("files", "Name at least one file.")
	}
	if len(files) > MaxFiles {
		wrong.Add("files", fmt.Sprintf("Send at most %d files at a time.", MaxFiles))
	}
	for i, f := range files {
		field := fmt.Sprintf("files[%d]", i)
		if f.Kind != KindPhoto && f.Kind != KindSignature {
			wrong.Add(field+".kind", "A file is a photo or a signature.")
		}
		if f.Size <= 0 || f.Size > MaxSize {
			wrong.Add(field+".size", fmt.Sprintf("A file is at most %d MB.", MaxSize>>20))
		}
		if !digest.MatchString(f.MD5) {
			wrong.Add(field+".md5", "The MD5 is 32 lowercase hex digits.")
		}
	}
	return wrong.Err()
}

// TypeOf is a kind's file type and extension: the app's photos are JPEG, its
// signatures PNG (audit S4).
func TypeOf(kind string) (contentType, extension string) {
	if kind == KindSignature {
		return "image/png", ".png"
	}
	return "image/jpeg", ".jpg"
}
