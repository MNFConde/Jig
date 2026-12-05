package command

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestValidateResult(t *testing.T) {
	tests := []struct {
		name    string
		result  Result
		wantErr bool
	}{
		{name: "successful result", result: Result{ExitCode: 0}},
		{name: "nonzero exit is still a known result", result: Result{ExitCode: 7}},
		{name: "bounded truncated output", result: Result{ExitCode: 0, Stdout: strings.Repeat("x", OutputLimit), StdoutTruncated: true}},
		{name: "negative exit below sentinel", result: Result{ExitCode: -2, Error: "failed"}, wantErr: true},
		{name: "maximum accepted exit", result: Result{ExitCode: 255}},
		{name: "exit above confirmation range", result: Result{ExitCode: 256}, wantErr: true},
		{name: "historical unknown result without diagnostic", result: Result{ExitCode: -1}},
		{name: "historical result with extra diagnostic", result: Result{ExitCode: 0, Error: "diagnostic"}},
		{name: "oversized output", result: Result{ExitCode: 0, Stdout: strings.Repeat("x", OutputLimit+1)}, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateResult(test.result)
			if (err != nil) != test.wantErr {
				t.Fatalf("ValidateResult(%+v) error = %v, want error %v", test.result, err, test.wantErr)
			}
			if test.wantErr && !errors.Is(err, ErrInvalidResult) {
				t.Fatalf("validation error %v does not wrap ErrInvalidResult", err)
			}
		})
	}
}

func TestDecodeResultJSONValidatesFields(t *testing.T) {
	result, err := DecodeResultJSON([]byte(`{"exit_code":7,"stdout":"out","stderr":"err","stdout_truncated":false,"stderr_truncated":false}`))
	if err != nil {
		t.Fatal(err)
	}
	if result.ExitCode != 7 || result.Stdout != "out" || result.Stderr != "err" {
		t.Fatalf("decoded result = %+v", result)
	}

	for _, input := range []string{
		`null`,
		`{"exit_code":-1,"stdout":"","stderr":"","stdout_truncated":false,"stderr_truncated":false,"unknown":true}`,
		`{"exit_code":-1,"stdout":null,"stderr":"","stdout_truncated":false,"stderr_truncated":false}`,
		`{"exit_code":-1,"stdout":"","stderr":"","stdout_truncated":false}`,
		`{"exit_code":-2,"stdout":"","stderr":"","stdout_truncated":false,"stderr_truncated":false}`,
		`{"exit_code":256,"stdout":"","stderr":"","stdout_truncated":false,"stderr_truncated":false}`,
		`{"exit_code":0,"stdout":"","stderr":"","stdout_truncated":false,"stderr_truncated":false,"error":7}`,
		`{"exit_code":0,"stdout":"","stderr":"","stdout_truncated":false,"stderr_truncated":false} {}`,
		`{"exit_code":0,"stdout":"` + strings.Repeat("x", OutputLimit+1) + `","stderr":"","stdout_truncated":false,"stderr_truncated":false}`,
	} {
		if _, err := DecodeResultJSON([]byte(input)); !errors.Is(err, ErrInvalidResult) {
			t.Errorf("DecodeResultJSON(%q) error = %v, want ErrInvalidResult", input[:min(len(input), 80)], err)
		}
	}

	legacy, err := DecodeResultJSON([]byte(`{"exit_code":-1,"stdout":"","stderr":"","stdout_truncated":false,"stderr_truncated":false}`))
	if err != nil || legacy.ExitCode != -1 || legacy.Error != "" {
		t.Fatalf("legacy unknown result acceptance = %+v, error=%v", legacy, err)
	}
	legacy, err = DecodeResultJSON([]byte(`{"exit_code":0,"stdout":"","stderr":"","stdout_truncated":false,"stderr_truncated":false,"error":"legacy diagnostic"}`))
	if err != nil || legacy.Error != "legacy diagnostic" {
		t.Fatalf("legacy extra diagnostic acceptance = %+v, error=%v", legacy, err)
	}
}

func TestResultJSONFieldNamesStayCompatible(t *testing.T) {
	data, err := json.Marshal(Result{ExitCode: -1, Error: "canceled"})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"exit_code", "stdout", "stderr", "stdout_truncated", "stderr_truncated", "error"} {
		if _, ok := fields[field]; !ok && field != "error" {
			t.Errorf("JSON result is missing field %q: %s", field, data)
		}
	}
	if _, ok := fields["error"]; !ok {
		t.Errorf("JSON result is missing error diagnostic: %s", data)
	}
}
