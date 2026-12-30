package shortlink

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/TomyJan/MoeURL/internal/auth"
	"github.com/TomyJan/MoeURL/internal/db/sqlc"
)

const maxSelectionItems = 100

var ErrSelectionLimit = errors.New("short link selection limit exceeded")

type SelectionInput struct {
	ListExportInput
	NoteQuery string
}

type SelectionOwner struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Nickname string `json:"nickname"`
}

type SelectionItem struct {
	ID        string          `json:"id"`
	UpdatedAt time.Time       `json:"updatedAt"`
	URL       string          `json:"url"`
	Title     string          `json:"title"`
	Tags      []string        `json:"tags"`
	Owner     *SelectionOwner `json:"owner,omitempty"`
}

type SelectionResult struct {
	Items []SelectionItem `json:"items"`
}

type SelectionPort interface {
	SelectOwn(context.Context, auth.CurrentUser, SelectionInput) (SelectionResult, error)
	SelectAdmin(context.Context, auth.CurrentUser, SelectionInput) (SelectionResult, error)
}

func decodeSelection(body io.Reader) (SelectionInput, error) {
	input, err := decodeNoteSearch(body, true)
	if err != nil {
		return SelectionInput{}, err
	}
	return SelectionInput{ListExportInput: ListExportInput{Status: input.Status, Query: input.Query, Tag: input.Tag, NoteStatus: input.NoteStatus}, NoteQuery: input.NoteQuery}, nil
}

// SelectOwn returns a bounded current-filter snapshot for the authenticated owner.
func (s *Service) SelectOwn(ctx context.Context, actor auth.CurrentUser, input SelectionInput) (SelectionResult, error) {
	return s.selectFiltered(ctx, actor, input, false)
}

// SelectAdmin returns a bounded current-filter snapshot under current admin grants.
func (s *Service) SelectAdmin(ctx context.Context, actor auth.CurrentUser, input SelectionInput) (SelectionResult, error) {
	return s.selectFiltered(ctx, actor, input, true)
}

func (s *Service) selectFiltered(ctx context.Context, actor auth.CurrentUser, input SelectionInput, admin bool) (SelectionResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if input.Status != "" && !isAllowedStatus(input.Status) {
		return SelectionResult{}, ErrInvalidStatus
	}
	query, tag, err := normalizeListFilters(ListInput{Query: input.Query, Tag: input.Tag})
	if err != nil {
		return SelectionResult{}, err
	}
	noteStatus, err := normalizeNoteStatus(input.NoteStatus)
	if err != nil {
		return SelectionResult{}, err
	}
	noteQuery, err := normalizeNoteQuery(input.NoteQuery)
	if err != nil {
		return SelectionResult{}, err
	}
	actorID, err := parseNoteID(actor.ID)
	if err != nil {
		return SelectionResult{}, ErrPermissionDenied
	}
	q, finish, err := s.noteListQueries(ctx, actor, noteStatus, admin, true)
	if err != nil {
		return SelectionResult{}, err
	}
	defer finish()
	rows, err := q.SelectShortLinksForFilter(ctx, sqlc.SelectShortLinksForFilterParams{
		IsAdmin: admin, ActorID: uuidToPgtype(actorID), Status: input.Status, Tag: tag,
		NoteStatus: noteStatus, NoteQuery: noteQuery, Query: query,
	})
	if err != nil {
		return SelectionResult{}, err
	}
	if len(rows) > maxSelectionItems {
		return SelectionResult{}, ErrSelectionLimit
	}
	result := SelectionResult{Items: make([]SelectionItem, 0, len(rows))}
	for _, row := range rows {
		item := SelectionItem{ID: uuidFromPgtype(row.ID), UpdatedAt: row.UpdatedAt.Time, URL: buildShortLinkURL(row.DomainHost, row.Slug), Title: row.Title, Tags: metadataTags(row.Tags)}
		if admin {
			item.Owner = &SelectionOwner{ID: uuidFromPgtype(row.OwnerID), Username: row.OwnerUsername, Nickname: row.OwnerNickname}
		}
		result.Items = append(result.Items, item)
	}
	return result, nil
}
