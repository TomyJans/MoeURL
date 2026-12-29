package oidc

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	maxOIDCGroupClaimNameRunes = 128
	maxOIDCGroupMappings       = 100
	maxOIDCExternalGroupRunes  = 256
	maxOIDCClaimGroups         = 100
)

// GroupMappingConfig is the provider-scoped, administrator-controlled mapping.
// GroupKey is a canonical custom-group UUID; builtin groups are never accepted.
type GroupMappingConfig struct {
	Enabled   bool               `json:"enabled"`
	ClaimName string             `json:"claimName"`
	Mappings  []GroupMappingRule `json:"mappings"`
}

type GroupMappingRule struct {
	ExternalValue string `json:"externalValue"`
	GroupKey      string `json:"groupKey"`
}

func normalizeGroupMapping(input GroupMappingConfig) (GroupMappingConfig, error) {
	result := GroupMappingConfig{Enabled: input.Enabled, ClaimName: input.ClaimName}
	if !utf8.ValidString(result.ClaimName) || utf8.RuneCountInString(result.ClaimName) > maxOIDCGroupClaimNameRunes || hasControl(result.ClaimName) {
		return GroupMappingConfig{}, ErrInvalidInput
	}
	if result.Enabled && blankGroupMappingField(result.ClaimName) {
		return GroupMappingConfig{}, ErrInvalidInput
	}
	if len(input.Mappings) > maxOIDCGroupMappings {
		return GroupMappingConfig{}, ErrInvalidInput
	}
	seenValues := make(map[string]struct{}, len(input.Mappings))
	result.Mappings = make([]GroupMappingRule, 0, len(input.Mappings))
	for _, mapping := range input.Mappings {
		value := mapping.ExternalValue
		groupKey := mapping.GroupKey
		id, err := uuid.Parse(groupKey)
		if !utf8.ValidString(value) || blankGroupMappingField(value) || utf8.RuneCountInString(value) > maxOIDCExternalGroupRunes || hasControl(value) || err != nil || id == uuid.Nil || id.String() != groupKey {
			return GroupMappingConfig{}, ErrInvalidInput
		}
		if _, exists := seenValues[value]; exists {
			return GroupMappingConfig{}, ErrInvalidInput
		}
		seenValues[value] = struct{}{}
		result.Mappings = append(result.Mappings, GroupMappingRule{ExternalValue: value, GroupKey: groupKey})
	}
	slices.SortFunc(result.Mappings, func(left, right GroupMappingRule) int {
		return strings.Compare(left.ExternalValue, right.ExternalValue)
	})
	return result, nil
}

// blankGroupMappingField mirrors JavaScript trim's whitespace-only check while preserving every accepted string exactly.
func blankGroupMappingField(value string) bool {
	return strings.TrimFunc(value, func(r rune) bool {
		return r == '\uFEFF' || unicode.IsSpace(r)
	}) == ""
}

func decodeGroupMapping(data []byte) (GroupMappingConfig, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return GroupMappingConfig{}, nil
	}
	var config GroupMappingConfig
	if err := json.Unmarshal(data, &config); err != nil {
		return GroupMappingConfig{}, err
	}
	return normalizeGroupMapping(config)
}

func extractGroupClaim(raw json.RawMessage, claimName string) ([]string, error) {
	if claimName == "" || !utf8.Valid(raw) {
		return nil, ErrLoginFailed
	}
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return nil, ErrLoginFailed
	}
	var values []string
	trimmed := bytes.TrimSpace(raw)
	if !validJSONSurrogatePairs(trimmed) {
		return nil, ErrLoginFailed
	}
	if len(trimmed) > 0 && trimmed[0] == '"' {
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return nil, ErrLoginFailed
		}
		values = []string{value}
	} else if err := json.Unmarshal(trimmed, &values); err != nil || len(values) == 0 || len(values) > maxOIDCClaimGroups {
		return nil, ErrLoginFailed
	}
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		if !utf8.ValidString(value) || value == "" || utf8.RuneCountInString(value) > maxOIDCExternalGroupRunes || hasControl(value) {
			return nil, ErrLoginFailed
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	slices.Sort(result)
	return result, nil
}

// validJSONSurrogatePairs prevents encoding/json from silently replacing malformed
// UTF-16 escapes while leaving literal replacement characters and escape text intact.
func validJSONSurrogatePairs(raw []byte) bool {
	for index := 0; index < len(raw); index++ {
		if raw[index] != '\\' {
			continue
		}
		index++
		if index >= len(raw) {
			return false
		}
		if raw[index] != 'u' {
			continue
		}
		if index+4 >= len(raw) {
			return false
		}
		value, err := strconv.ParseUint(string(raw[index+1:index+5]), 16, 16)
		if err != nil {
			return false
		}
		index += 4
		if value >= 0xDC00 && value <= 0xDFFF {
			return false
		}
		if value < 0xD800 || value > 0xDBFF {
			continue
		}
		if index+6 >= len(raw) || raw[index+1] != '\\' || raw[index+2] != 'u' {
			return false
		}
		low, err := strconv.ParseUint(string(raw[index+3:index+7]), 16, 16)
		if err != nil || low < 0xDC00 || low > 0xDFFF {
			return false
		}
		index += 6
	}
	return true
}

func hasControl(value string) bool {
	return strings.IndexFunc(value, unicode.IsControl) >= 0
}

func mappingByExternalValue(config GroupMappingConfig) map[string]string {
	result := make(map[string]string, len(config.Mappings))
	for _, mapping := range config.Mappings {
		result[mapping.ExternalValue] = mapping.GroupKey
	}
	return result
}
