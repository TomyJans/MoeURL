package shortlink

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestMergeBatchTagsDestinationInSources preserves an existing destination while removing other sources.
func TestMergeBatchTagsDestinationInSources(t *testing.T) {
	for _, tc := range []struct {
		before, sources []string
		target          string
		want            []string
	}{
		{[]string{"A", "其他", "B"}, []string{"A", "B"}, "C", []string{"C", "其他"}},
		{[]string{"B", "其他", "A"}, []string{"A", "B"}, "C", []string{"C", "其他"}},
		{[]string{"A", "其他", "C", "B"}, []string{"A", "B"}, "C", []string{"其他", "C"}},
		{[]string{"工作", "其他", "Work"}, []string{"工作", "Work"}, "工作", []string{"工作", "其他"}},
		{[]string{"Work", "其他", "工作"}, []string{"工作", "Work"}, "工作", []string{"其他", "工作"}},
		{[]string{"Work", "其他"}, []string{"工作", "Work"}, "工作", []string{"工作", "其他"}},
		{[]string{"工作", "其他"}, []string{"工作", "Work"}, "工作", []string{"工作", "其他"}},
		{[]string{"其他"}, []string{"工作", "Work"}, "工作", []string{"其他"}},
		{[]string{}, []string{"A", "B"}, "C", []string{}},
		{[]string{"C", "A", "B", "x"}, []string{"A", "B"}, "C", []string{"C", "x"}},
		{[]string{"A", "B", "x", "C"}, []string{"A", "B"}, "C", []string{"x", "C"}},
	} {
		t.Run(fmt.Sprint(tc.before, tc.sources, tc.target), func(t *testing.T) {
			before := slices.Clone(tc.before)
			sources := slices.Clone(tc.sources)
			got := mergeBatchTags(tc.before, tc.sources, tc.target)
			require.Equal(t, tc.want, got)
			require.Equal(t, before, tc.before)
			require.Equal(t, sources, tc.sources)
			require.Equal(t, got, mergeBatchTags(got, tc.sources, tc.target))
			slices.Reverse(sources)
			require.Equal(t, got, mergeBatchTags(tc.before, sources, tc.target))
		})
	}
}

// TestMergeBatchTagsProperties checks bounded unique output and untouched-tag ordering over all small subsets.
func TestMergeBatchTagsProperties(t *testing.T) {
	universe := []string{"x", "A", "y", "B", "C", "z", "0", "1", "2", "3"}
	for mask := 0; mask < 1<<len(universe); mask++ {
		existing := []string{}
		for index, tag := range universe {
			if mask&(1<<index) != 0 {
				existing = append(existing, tag)
			}
		}
		for _, target := range []string{"C", "A", "new"} {
			result := mergeBatchTags(existing, []string{"A", "B"}, target)
			require.LessOrEqual(t, len(result), len(existing))
			seen := map[string]bool{}
			for _, tag := range result {
				require.False(t, seen[tag])
				seen[tag] = true
			}
			untouched := func(tags []string) []string {
				return slices.DeleteFunc(slices.Clone(tags), func(tag string) bool { return tag == "A" || tag == "B" || tag == target })
			}
			require.Equal(t, untouched(existing), untouched(result))
			require.Equal(t, result, mergeBatchTags(result, []string{"A", "B"}, target))
		}
	}
}

// TestBatchTagMergeNormalization protects direct callers from ambiguous sources and lossy versions.
func TestBatchTagMergeNormalization(t *testing.T) {
	valid := BatchTagMergeInput{Items: []BatchTagItem{{ID: "10000000-0000-4000-8000-000000000001", ExpectedUpdatedAt: "2026-12-30T03:00:00.123456789Z"}}, FromTags: []string{" Work ", "工作"}, ToTag: " 工作 "}
	ids, versions, from, to, err := normalizeBatchTagMerge(valid)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	require.Len(t, versions, 1)
	require.Equal(t, []string{"Work", "工作"}, from)
	require.Equal(t, "工作", to)
	for _, tc := range []struct {
		name    string
		sources []string
		target  string
		ok      bool
	}{
		{"one source", []string{"a"}, "b", false},
		{"nil sources", nil, "b", false},
		{"trim duplicate", []string{"a", " a "}, "b", false},
		{"case distinct", []string{"a", "A"}, "A", true},
		{"32 scalar", []string{strings.Repeat("😀", 32), "a"}, "b", true},
		{"33 source scalar", []string{strings.Repeat("😀", 33), "a"}, "b", false},
		{"33 target scalar", []string{"a", "b"}, strings.Repeat("😀", 33), false},
		{"source control", []string{"\ta", "b"}, "c", false},
		{"target control", []string{"a", "b"}, "c\n", false},
		{"unicode control", []string{"a\u0085", "b"}, "c", false},
		{"source utf8", []string{string([]byte{0xff}), "b"}, "c", false},
		{"target utf8", []string{"a", "b"}, string([]byte{0xff}), false},
		{"empty source", []string{" ", "b"}, "c", false},
		{"empty target", []string{"a", "b"}, " ", false},
		{"BOM retained", []string{"\ufeffa", "a"}, "a", true},
		{"Go space", []string{"\u2003a\u00a0", "b"}, "c", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := valid
			in.FromTags = tc.sources
			in.ToTag = tc.target
			_, _, _, _, err := normalizeBatchTagMerge(in)
			if tc.ok {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrInvalidInput)
			}
		})
	}
	for _, count := range []int{2, 10, 11} {
		in := valid
		in.FromTags = make([]string, count)
		for i := range in.FromTags {
			in.FromTags[i] = fmt.Sprint(i)
		}
		_, _, _, _, err := normalizeBatchTagMerge(in)
		if count <= 10 {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, ErrInvalidInput)
		}
	}
	for _, count := range []int{0, 1, 100, 101} {
		in := valid
		in.Items = make([]BatchTagItem, count)
		for i := range in.Items {
			in.Items[i] = BatchTagItem{ID: fmt.Sprintf("10000000-0000-4000-8000-%012d", i+1), ExpectedUpdatedAt: valid.Items[0].ExpectedUpdatedAt}
		}
		_, _, _, _, err := normalizeBatchTagMerge(in)
		if count == 1 || count == 100 {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, ErrInvalidInput)
		}
	}
	for _, version := range []string{"0000-01-01T00:00:00Z", "0001-01-01T00:00:00Z", "9999-12-31T23:59:59-01:00", "2026-12-30T03:00:00.1234567890Z", "2026-12-30t03:00:00Z"} {
		in := valid
		in.Items = []BatchTagItem{{ID: valid.Items[0].ID, ExpectedUpdatedAt: version}}
		_, _, _, _, err := normalizeBatchTagMerge(in)
		require.ErrorIs(t, err, ErrInvalidInput)
	}
	in := valid
	in.Items = append(slices.Clone(valid.Items), valid.Items...)
	_, _, _, _, err = normalizeBatchTagMerge(in)
	require.ErrorIs(t, err, ErrInvalidInput)
}
