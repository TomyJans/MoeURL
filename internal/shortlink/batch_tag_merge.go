package shortlink

import (
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
)

// BatchTagMergeInput pins a bounded selection and multiple exact tag sources.
type BatchTagMergeInput struct {
	Items    []BatchTagItem `json:"items"`
	FromTags []string       `json:"fromTags"`
	ToTag    string         `json:"toTag"`
}

// normalizeBatchTagMerge preserves full versions and rejects duplicate normalized sources for every caller.
func normalizeBatchTagMerge(input BatchTagMergeInput) ([]pgtype.UUID, map[uuid.UUID]time.Time, []string, string, error) {
	if len(input.FromTags) < 2 || len(input.FromTags) > 10 {
		return nil, nil, nil, "", ErrInvalidInput
	}
	from := make([]string, 0, len(input.FromTags))
	for _, raw := range input.FromTags {
		tag, err := normalizeRenameTag(raw)
		if err != nil || slices.Contains(from, tag) {
			return nil, nil, nil, "", ErrInvalidInput
		}
		from = append(from, tag)
	}
	to, err := normalizeRenameTag(input.ToTag)
	if err != nil {
		return nil, nil, nil, "", err
	}
	items := make([]BatchNoteClearItem, len(input.Items))
	for i, item := range input.Items {
		items[i] = BatchNoteClearItem{ID: item.ID, ExpectedUpdatedAt: item.ExpectedUpdatedAt}
	}
	ids, versions, err := normalizeBatchNoteItems(items, false)
	if err != nil {
		return nil, nil, nil, "", err
	}
	main := make(map[uuid.UUID]time.Time, len(versions))
	for id, version := range versions {
		main[id] = version.main
	}
	return ids, main, from, to, nil
}

// mergeBatchTags retains an existing destination or replaces the earliest source without moving other tags.
func mergeBatchTags(existing, from []string, to string) []string {
	hasDestination := slices.Contains(existing, to)
	result := make([]string, 0, len(existing))
	for _, tag := range existing {
		if tag == to || !slices.Contains(from, tag) {
			result = append(result, tag)
		} else if !hasDestination {
			result = append(result, to)
			hasDestination = true
		}
	}
	return result
}
