package http

import (
	"slices"
	"strconv"
	"time"

	"github.com/kiflet/backend/internal/platform/api"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/text"
)

// Code is a code with the words the office reads for it. kind says what it is
// a code of (text.KindStatus, text.KindVehicleType).
func Code[T ~string](kind string, code T) api.CodeLabel {
	return api.CodeLabel{Code: string(code), Label: text.Label(text.English, text.Office, kind, string(code))}
}

// Codes are codes with their words, in the order given.
func Codes[T ~string](kind string, codes []T) []api.CodeLabel {
	out := make([]api.CodeLabel, len(codes))
	for i, c := range codes {
		out[i] = Code(kind, c)
	}
	return out
}

// Tabs are a list's tabs, with how many records each has.
func Tabs[T ~string](kind string, tabs []T, count map[T]int) []api.Tab {
	out := make([]api.Tab, len(tabs))
	for i, t := range tabs {
		out[i] = api.Tab{Code: string(t), Label: Code(kind, t).Label, Count: count[t]}
	}
	return out
}

// Tab is the tab of a list that is asked for: the first, unless one is named.
func Tab[T ~string](asked *string, tabs []T) (T, error) {
	if asked == nil || *asked == "" {
		return tabs[0], nil
	}
	if !slices.Contains(tabs, T(*asked)) {
		return "", apperror.Invalid("tab", "There is no tab "+strconv.Quote(*asked)+".")
	}
	return T(*asked), nil
}

// OnPage are the records of one page of a list (Page); past its end, none.
func OnPage[T any](list []T, number, length int) []T {
	from := len(list)
	if number-1 <= len(list)/length {
		from = min((number-1)*length, len(list))
	}
	return list[from:min(from+length, len(list))]
}

// UTC is a time as the API writes it; nil stays nil.
func UTC(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	return new(t.UTC())
}
