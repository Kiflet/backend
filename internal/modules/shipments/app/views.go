package app

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/kiflet/backend/internal/modules/identity"
	"github.com/kiflet/backend/internal/modules/shipments/store"
	"github.com/kiflet/backend/internal/platform/apperror"
	"github.com/kiflet/backend/internal/platform/database"
)

// What a person may save.
const (
	maxViews     = 20
	maxViewName  = 40
	maxViewQuery = 1000
)

// Views are the views of the list of loads that people save, each for
// themselves (FR-009 AC-009.6).
type Views struct{ db database.Conn }

// NewViews makes Views.
func NewViews(db database.Conn) *Views { return &Views{db: db} }

// View is a filter of the list under a name.
type View struct {
	ID   uuid.UUID
	Name string
	// Query is the filter as the list's query string has it.
	Query string
}

// List is someone's views, by name.
func (v *Views) List(ctx context.Context, by identity.Actor) ([]View, error) {
	rows, err := store.New(v.db).ListSavedFilters(ctx, store.ListSavedFiltersParams{
		TenantID: by.TenantID, UserID: by.UserID,
	})
	if err != nil {
		return nil, fmt.Errorf("list the saved views: %w", err)
	}
	views := make([]View, len(rows))
	for i, r := range rows {
		views[i] = viewOf(r)
	}
	return views, nil
}

func viewOf(f store.SavedFilter) View { return View{ID: f.ID, Name: f.Name, Query: f.Query} }

// Save keeps a view, in place of the one that has its name.
func (v *Views) Save(ctx context.Context, by identity.Actor, name, query string) (View, error) {
	name = strings.Join(strings.Fields(name), " ")
	switch {
	case name == "":
		return View{}, apperror.Invalid("name", "Name the view, for example “Late to Djibouti”.")
	case utf8.RuneCountInString(name) > maxViewName:
		return View{}, apperror.Invalid("name", fmt.Sprintf("Keep the name under %d characters.", maxViewName))
	case query == "":
		return View{}, apperror.Invalid("name", "Choose a filter or a tab first: this view shows every shipment.")
	case len(query) > maxViewQuery:
		return View{}, apperror.Invalid("name", "That filter is too long to save.")
	}
	if err := v.hasRoom(ctx, by, name); err != nil {
		return View{}, err
	}
	saved, err := store.New(v.db).SaveFilter(ctx, store.SaveFilterParams{
		TenantID: by.TenantID, UserID: by.UserID, Name: name, Query: query,
	})
	if err != nil {
		return View{}, fmt.Errorf("save a view: %w", err)
	}
	return viewOf(saved), nil
}

// hasRoom refuses a view more than a person may have, unless it replaces one.
func (v *Views) hasRoom(ctx context.Context, by identity.Actor, name string) error {
	views, err := v.List(ctx, by)
	if err != nil {
		return err
	}
	if len(views) < maxViews || slices.ContainsFunc(views, func(v View) bool { return v.Name == name }) {
		return nil
	}
	return apperror.Invalid("name", fmt.Sprintf(
		"You have %d saved views, the most there can be. Remove one first.", maxViews))
}

// Remove deletes one of someone's views.
func (v *Views) Remove(ctx context.Context, by identity.Actor, id uuid.UUID) error {
	n, err := store.New(v.db).DeleteSavedFilter(ctx, store.DeleteSavedFilterParams{
		ID: id, TenantID: by.TenantID, UserID: by.UserID,
	})
	if err != nil {
		return fmt.Errorf("remove a view: %w", err)
	}
	if n == 0 {
		return apperror.NotFound("That view was already removed.")
	}
	return nil
}
