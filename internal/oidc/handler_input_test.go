package oidc

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
)

// TestHandlerManagementPreservesUnicode rejects malformed source strings before
// the JSON decoder can replace them, while preserving valid mapping values exactly.
func TestHandlerManagementPreservesUnicode(t *testing.T) {
	for _, test := range []struct {
		name  string
		raw   string
		want  string
		valid bool
	}{
		{name: "literal replacement character", raw: `"�"`, want: "�", valid: true},
		{name: "escaped replacement character", raw: `"\ufffd"`, want: "�", valid: true},
		{name: "surrogate pair", raw: `"\ud83d\ude00"`, want: "😀", valid: true},
		{name: "literal escape text", raw: `"\\ud800"`, want: `\ud800`, valid: true},
		{name: "unpaired high surrogate", raw: `"\ud800"`},
		{name: "unpaired low surrogate", raw: `"\udfff"`},
		{name: "invalid UTF-8", raw: "\"" + string([]byte{0xff}) + "\""},
	} {
		for _, operation := range []string{"create", "update"} {
			t.Run(test.name+"/"+operation, func(t *testing.T) {
				providers := &providerPortStub{}
				handler := NewHandler(providers, nil, false, nil)
				body := `{"groupMapping":{"enabled":true,"claimName":"groups","mappings":[{"externalValue":` + test.raw + `,"groupKey":"123e4567-e89b-12d3-a456-426614174000"}]}}`
				response := httptest.NewRecorder()
				request := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/"+operation, strings.NewReader(body))
				if operation == "create" {
					handler.Create(response, request)
				} else {
					handler.Update(response, request)
				}
				if response.Code != http.StatusOK {
					t.Fatalf("management status = %d", response.Code)
				}
				if !test.valid {
					if len(providers.calls) != 0 || !strings.Contains(response.Body.String(), `"code":100001`) {
						t.Fatalf("malformed source reached service or was accepted: calls=%v response=%s", providers.calls, response.Body)
					}
					return
				}
				if len(providers.calls) != 1 {
					t.Fatalf("valid source service calls = %v", providers.calls)
				}
				mapping := providers.createInput.GroupMapping
				if operation == "update" {
					mapping = providers.updateInput.GroupMapping
				}
				if len(mapping.Mappings) != 1 || mapping.Mappings[0].ExternalValue != test.want {
					t.Fatalf("decoded mapping changed: %#v", mapping)
				}
			})
		}
	}
}

// TestDecodeProviderInputRejectsUnreadableAndOversizedBodies preserves bounded
// management request handling when validating the raw JSON before decoding.
func TestDecodeProviderInputRejectsUnreadableAndOversizedBodies(t *testing.T) {
	for _, test := range []struct {
		name    string
		request *http.Request
	}{
		{name: "read failure", request: httptest.NewRequest(http.MethodPost, "/create", iotest.ErrReader(errors.New("body read failure")))},
		{name: "body limit", request: httptest.NewRequest(http.MethodPost, "/create", strings.NewReader(`{"key":"`+strings.Repeat("a", maxProviderBodyBytes)+`"}`))},
	} {
		t.Run(test.name, func(t *testing.T) {
			if decodeProviderInput(httptest.NewRecorder(), test.request, &CreateProviderInput{}) {
				t.Fatal("invalid body was accepted")
			}
		})
	}
}
