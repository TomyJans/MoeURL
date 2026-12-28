package oidc

import (
	"encoding/json"
	"errors"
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
		{name: "null", raw: `null`},
		{name: "number", raw: `42`},
		{name: "mixed array", raw: `["staff",42]`},
		{name: "empty value", raw: `""`},
		{name: "overlong value", raw: `"` + tooLong + `"`},
		{name: "too many groups", raw: marshalGroupTestValue(t, tooMany)},
		{name: "control character", raw: `"staff\u0000admin"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := extractGroupClaim(json.RawMessage(test.raw), "groups"); !errors.Is(err, ErrLoginFailed) {
				t.Fatalf("extractGroupClaim() error = %v, want ErrLoginFailed", err)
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
