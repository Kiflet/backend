package domain

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/kiflet/backend/internal/platform/apperror"
)

func TestCheckFiles(t *testing.T) {
	const md5 = "0123456789abcdef0123456789abcdef"
	photo := File{KindPhoto, MaxSize, md5}
	if err := CheckFiles(slices.Repeat([]File{photo, {KindSignature, 1, md5}}, MaxFiles/2)); err != nil {
		t.Errorf("as many as there may be: %v", err)
	}
	for name, c := range map[string]struct {
		files []File
		wrong []string
	}{
		"none":                 {nil, []string{"files"}},
		"too many":             {slices.Repeat([]File{photo}, MaxFiles+1), []string{"files"}},
		"nothing right":        {[]File{photo, {"video", MaxSize + 1, "abc"}}, []string{"files[1].kind", "files[1].md5", "files[1].size"}},
		"empty":                {[]File{{KindPhoto, 0, md5}}, []string{"files[0].size"}},
		"a digest in capitals": {[]File{{KindPhoto, 1, strings.ToUpper(md5)}}, []string{"files[0].md5"}},
	} {
		e, ok := apperror.As(CheckFiles(c.files))
		if !ok || !slices.Equal(slices.Sorted(maps.Keys(e.FieldMessages())), c.wrong) {
			t.Errorf("%s: %+v, want %v", name, e, c.wrong)
		}
	}
}

func TestTypeOf(t *testing.T) {
	if contentType, extension := TypeOf(KindSignature); contentType != "image/png" || extension != ".png" {
		t.Errorf("a signature is %s, %s", contentType, extension)
	}
	if contentType, extension := TypeOf(KindPhoto); contentType != "image/jpeg" || extension != ".jpg" {
		t.Errorf("a photo is %s, %s", contentType, extension)
	}
}
