package domain

import "strings"

// known is what a user agent says when it is a browser's or a system's. The
// order matters: Edge says that it is Chrome too, and Chrome that it is Safari.
type known struct {
	name  string
	marks []string
}

var browsers = []known{
	{"Edge", []string{"Edg/", "EdgA/", "EdgiOS/"}},
	{"Opera", []string{"OPR/", "Opera"}},
	{"Samsung Internet", []string{"SamsungBrowser/"}},
	{"Firefox", []string{"Firefox/", "FxiOS/"}},
	{"Chrome", []string{"Chrome/", "CriOS/"}},
	{"Safari", []string{"Safari/"}},
}

var systems = []known{
	{"Android", []string{"Android"}},
	{"iPhone", []string{"iPhone"}},
	{"iPad", []string{"iPad"}},
	{"Windows", []string{"Windows"}},
	{"ChromeOS", []string{"CrOS"}},
	{"Mac", []string{"Macintosh"}},
	{"Linux", []string{"Linux"}},
}

// unknownLetters is how much is shown of a user agent that says neither.
const unknownLetters = 60

// Device names a browser the way people know it, "Chrome on Android", from its
// user agent, which is cut short when it is not one of the known.
func Device(userAgent string) string {
	browser, system := nameIn(userAgent, browsers), nameIn(userAgent, systems)
	switch {
	case browser != "" && system != "":
		return browser + " on " + system
	case browser != "" || system != "":
		return browser + system
	}
	if letters := []rune(userAgent); len(letters) > unknownLetters {
		return string(letters[:unknownLetters-1]) + "…"
	}
	return userAgent
}

func nameIn(userAgent string, all []known) string {
	for _, k := range all {
		for _, mark := range k.marks {
			if strings.Contains(userAgent, mark) {
				return k.name
			}
		}
	}
	return ""
}
