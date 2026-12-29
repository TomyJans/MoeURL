package oidc

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestExtractGroupClaimAcceptsSingleStringAndStringArray(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  string
		want []string
	}{
		{name: "single string", raw: `"staff"`, want: []string{"staff"}},
		{name: "array sorted and deduplicated", raw: `["support","staff","support"]`, want: []string{"staff", "support"}},
		{name: "replacement character", raw: `"�"`, want: []string{"�"}},
		{name: "escaped replacement character", raw: `"\ufffd"`, want: []string{"�"}},
		{name: "surrogate pair", raw: `"\ud83d\ude00"`, want: []string{"😀"}},
		{name: "array surrogate pair", raw: `["\uD83D\uDE00","\ufffd"]`, want: []string{"�", "😀"}},
		{name: "literal escape text", raw: `"\\ud800"`, want: []string{`\ud800`}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := extractGroupClaim(json.RawMessage(test.raw), "groups")
			if err != nil {
				t.Fatalf("extractGroupClaim() error = %v", err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("extractGroupClaim() = %#v, want %#v", got, test.want)
			}
		})
	}
}

func TestExtractGroupClaimRejectsMissingMalformedAndOversizedClaims(t *testing.T) {
	tooMany := make([]string, maxOIDCClaimGroups+1)
	for index := range tooMany {
		tooMany[index] = "group"
	}
	tooLong := strings.Repeat("x", maxOIDCExternalGroupRunes+1)
	for _, test := range []struct {
		name string
		raw  string
	}{
		{name: "missing", raw: ""},
		{name: "unterminated string", raw: `"staff`},
		{name: "null", raw: `null`},
		{name: "number", raw: `42`},
		{name: "mixed array", raw: `["staff",42]`},
		{name: "empty value", raw: `""`},
		{name: "overlong value", raw: `"` + tooLong + `"`},
		{name: "too many groups", raw: marshalGroupTestValue(t, tooMany)},
		{name: "control character", raw: `"staff\u0000admin"`},
		{name: "unpaired high surrogate", raw: `"\ud800"`},
		{name: "unpaired low surrogate", raw: `"\udfff"`},
		{name: "high surrogate followed by character", raw: `"\ud800a"`},
		{name: "high surrogate followed by non-low escape", raw: `"\ud800\u0041"`},
		{name: "two high surrogates", raw: `"\ud800\ud800"`},
		{name: "array unpaired high surrogate", raw: `["staff","\ud800"]`},
		{name: "array unpaired low surrogate", raw: `["\udc00","staff"]`},
		{name: "truncated escape", raw: `"\u12`},
		{name: "invalid Unicode escape", raw: `"\uxxxx"`},
		{name: "trailing backslash", raw: "\"staff\\"},
		{name: "invalid second Unicode escape", raw: `"\ud800\uxxxx"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := extractGroupClaim(json.RawMessage(test.raw), "groups"); !errors.Is(err, ErrLoginFailed) {
				t.Fatalf("extractGroupClaim() error = %v, want ErrLoginFailed", err)
			}
		})
	}
}

func TestGroupMappingRuleLimitsAndUniqueness(t *testing.T) {
	const key = "123e4567-e89b-12d3-a456-426614174000"
	config := GroupMappingConfig{Enabled: true, ClaimName: "groups"}
	for i := 0; i < maxOIDCGroupMappings; i++ {
		config.Mappings = append(config.Mappings, GroupMappingRule{ExternalValue: fmt.Sprintf("team-%03d", i), GroupKey: key})
	}
	if _, err := normalizeGroupMapping(config); err != nil {
		t.Fatalf("maximum number of distinct rules rejected: %v", err)
	}
	config.Mappings = append(config.Mappings, GroupMappingRule{ExternalValue: "overflow", GroupKey: key})
	if _, err := normalizeGroupMapping(config); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("too many rules: %v", err)
	}
	config.Mappings = config.Mappings[:2]
	config.Mappings[1] = GroupMappingRule{ExternalValue: config.Mappings[0].ExternalValue, GroupKey: "123e4567-e89b-12d3-a456-426614174001"}
	if _, err := normalizeGroupMapping(config); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("ambiguous external value: %v", err)
	}
}

// TestGroupMappingNormalizationRejectsInvalidTargets protects the persisted
// configuration boundary used before login membership synchronization.
func TestGroupMappingNormalizationRejectsInvalidTargets(t *testing.T) {
	const key = "123e4567-e89b-12d3-a456-426614174000"
	for _, target := range []string{
		"", "guest", "user", "admin", "00000000-0000-0000-0000-000000000000",
		strings.ToUpper(key), " " + key, key + " ", strings.ReplaceAll(key, "-", ""),
	} {
		t.Run(target, func(t *testing.T) {
			_, err := normalizeGroupMapping(GroupMappingConfig{Enabled: true, ClaimName: "groups", Mappings: []GroupMappingRule{{ExternalValue: "staff", GroupKey: target}}})
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("target %q error = %v, want ErrInvalidInput", target, err)
			}
		})
	}
}

func marshalGroupTestValue(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal group test value: %v", err)
	}
	return string(encoded)
}

func TestExtractGroupClaimRejectsEmptyArray(t *testing.T) {
	if _, err := extractGroupClaim(json.RawMessage(`[]`), "groups"); !errors.Is(err, ErrLoginFailed) {
		t.Fatalf("extractGroupClaim() error = %v, want ErrLoginFailed", err)
	}
}

func TestGroupMappingPreservesExactNamesAndValuesAndAllowsSharedTarget(t *testing.T) {
	key := "123e4567-e89b-12d3-a456-426614174000"
	input := GroupMappingConfig{Enabled: true, ClaimName: " groups ", Mappings: []GroupMappingRule{
		{ExternalValue: " staff ", GroupKey: key},
		{ExternalValue: "staff", GroupKey: key},
	}}
	got, err := normalizeGroupMapping(input)
	if err != nil {
		t.Fatalf("normalizeGroupMapping() error = %v", err)
	}
	if got.ClaimName != input.ClaimName || got.Mappings[0].ExternalValue != " staff " || got.Mappings[1].ExternalValue != "staff" {
		t.Fatalf("mapping values were changed: %#v", got)
	}
}

func TestGroupMappingRejectsInvalidUTF8(t *testing.T) {
	if _, err := normalizeGroupMapping(GroupMappingConfig{ClaimName: string([]byte{0xff})}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("normalizeGroupMapping() error = %v, want ErrInvalidInput", err)
	}
	if _, err := extractGroupClaim(json.RawMessage{0xff}, "groups"); !errors.Is(err, ErrLoginFailed) {
		t.Fatalf("extractGroupClaim() error = %v, want ErrLoginFailed", err)
	}
}

func TestGroupMappingRejectsWhitespaceOnlyEnabledFields(t *testing.T) {
	key := "123e4567-e89b-12d3-a456-426614174000"
	if _, err := normalizeGroupMapping(GroupMappingConfig{Enabled: true, ClaimName: "  "}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("whitespace-only claim error = %v, want ErrInvalidInput", err)
	}
	if _, err := normalizeGroupMapping(GroupMappingConfig{Enabled: true, ClaimName: "\uFEFF"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("BOM-only claim error = %v, want ErrInvalidInput", err)
	}
	if _, err := normalizeGroupMapping(GroupMappingConfig{Enabled: true, ClaimName: " \uFEFF "}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("mixed whitespace/BOM claim error = %v, want ErrInvalidInput", err)
	}
	if _, err := normalizeGroupMapping(GroupMappingConfig{Enabled: true, ClaimName: "groups", Mappings: []GroupMappingRule{{ExternalValue: " \t", GroupKey: key}}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("whitespace-only external value error = %v, want ErrInvalidInput", err)
	}
	if _, err := normalizeGroupMapping(GroupMappingConfig{Enabled: true, ClaimName: "groups", Mappings: []GroupMappingRule{{ExternalValue: "\uFEFF", GroupKey: key}}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("BOM-only external value error = %v, want ErrInvalidInput", err)
	}
	if _, err := normalizeGroupMapping(GroupMappingConfig{Enabled: true, ClaimName: "groups", Mappings: []GroupMappingRule{{ExternalValue: " \uFEFF\u3000", GroupKey: key}}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("mixed whitespace/BOM external value error = %v, want ErrInvalidInput", err)
	}
	if _, err := normalizeGroupMapping(GroupMappingConfig{ClaimName: "  "}); err != nil {
		t.Fatalf("disabled mapping should preserve an unused claim name: %v", err)
	}
}
