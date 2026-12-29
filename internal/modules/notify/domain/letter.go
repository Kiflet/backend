package domain

import "strings"

// Letter lays out an email: the greeting, the paragraphs, and app's name to
// close it. It greets name by its first word.
func Letter(app, name string, paragraphs []string) string {
	greeting := "Hello"
	if words := strings.Fields(name); len(words) > 0 {
		greeting += " " + words[0]
	}
	var b strings.Builder
	b.WriteString(greeting + ",\n\n")
	for _, p := range paragraphs {
		b.WriteString(p + "\n\n")
	}
	b.WriteString("— " + app + "\n")
	return b.String()
}
