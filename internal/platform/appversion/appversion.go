// Package appversion says which versions of the driver app the server takes
// (docs/architecture.md, section 11, "The version gate and config").
package appversion

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
)

// Platforms are what X-App-Platform can name: the phones the app is built
// for. The PWA sends none, and is never too old: it is the server's own.
var Platforms = []string{"android", "ios"}

// ByPlatform is a version for each platform that has one.
type ByPlatform map[string]string

// Parse reads a setting: one version for every platform (1.4.0), or one
// for each named (android=1.4.0,ios=1.5.0). Empty is none.
func Parse(setting string) (ByPlatform, error) {
	out := ByPlatform{}
	if setting = strings.TrimSpace(setting); setting == "" {
		return out, nil
	}
	if !strings.Contains(setting, "=") {
		for _, p := range Platforms {
			out[p] = setting
		}
	} else {
		for part := range strings.SplitSeq(setting, ",") {
			platform, version, _ := strings.Cut(strings.TrimSpace(part), "=")
			out[platform] = version
		}
	}
	for platform, version := range out {
		if !known(platform) {
			return nil, fmt.Errorf("%q is not a platform (%s)", platform, strings.Join(Platforms, " or "))
		}
		if _, ok := parse(version); !ok {
			return nil, fmt.Errorf("%q is not a version such as 1.4.0", version)
		}
	}
	return out, nil
}

// Below says whether an app's version is older than its platform's here. A
// platform with none, or a version that can't be read, is never below: an
// app is refused only when it is surely too old.
func (b ByPlatform) Below(platform, version string) bool {
	want, ok := parse(b[platform])
	if !ok {
		return false
	}
	have, ok := parse(version)
	return ok && compare(have, want) < 0
}

func known(platform string) bool {
	for _, p := range Platforms {
		if p == platform {
			return true
		}
	}
	return false
}

// parse reads major.minor.patch, whatever follows a - or a + left out.
func parse(version string) (v [3]int, ok bool) {
	if i := strings.IndexAny(version, "-+"); i >= 0 {
		version = version[:i]
	}
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

func compare(a, b [3]int) int {
	return cmp.Or(cmp.Compare(a[0], b[0]), cmp.Compare(a[1], b[1]), cmp.Compare(a[2], b[2]))
}
