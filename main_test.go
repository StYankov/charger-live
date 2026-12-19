package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNoRemoteControl(t *testing.T) {
	api := service{}.routes()
	for _, action := range []string{"connect", "clear", "clear/review", "approve", "commands", "04", "devices", "register"} {
		out := httptest.NewRecorder()
		api.ServeHTTP(out, httptest.NewRequest(http.MethodPost, "/v1/"+action, nil))
		if out.Code != 404 {
			t.Fatalf("unexpected route %s", action)
		}
	}
	for _, path := range []string{"/v1/status?after=0", "/v1/vehicles", "/v1/recordings/abc/parts/0"} {
		out := httptest.NewRecorder()
		api.ServeHTTP(out, httptest.NewRequest(http.MethodGet, path, nil))
		if out.Code != 401 {
			t.Fatalf("unguarded %s", path)
		}
	}
}

func TestChunkValidation(t *testing.T) {
	valid := []byte(`{"table":"samples","rows":[{"t":123,"key":"7E8.0C","value":"0.035"}]}`)
	if table, err := validate(valid); err != nil || table != "samples" {
		t.Fatal("valid sample rejected")
	}
	for _, input := range []string{
		`{"table":"devices","rows":[{"message":"invalid"}]}`,
		`{"table":"events","rows":[]}`,
		`{"table":"raw","rows":[{"command":"010C","t":1}]}`,
		`{"table":"samples","rows":[{"key":"7E8.0C","t":1,"value":"NaN"}]}`,
		`{"table":"samples","rows":[{"key":"7E8.0C","t":1.5,"value":"1"}]}`,
		`{"table":"samples","rows":[{"key":"7E8.0C","t":1,"value":"1e999"}]}`,
		`{"table":"samples","rows":[{"key":"bogus","t":1,"value":"1"}]}`,
	} {
		if _, err := validate([]byte(input)); err == nil {
			t.Fatalf("invalid block accepted %s", input)
		}
	}
}
