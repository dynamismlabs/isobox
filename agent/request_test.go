package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"runner"
)

// Cloudflare's Worker passes the same cases (cloudflare/test/request.test.ts)
func TestChecksRequestsTheWayTheWorkerDoes(t *testing.T) {
	data, err := os.ReadFile("../testdata/requests.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name  string
		Body  json.RawMessage
		Error *Problem
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		// A string is the body as it is; anything else is its JSON
		body := []byte(c.Body)
		var text string
		if json.Unmarshal(c.Body, &text) == nil {
			body = []byte(text)
		}

		_, p := parseRequest(body)

		switch {
		case p == nil && c.Error != nil:
			t.Errorf("%s: accepted, want %q", c.Name, c.Error.Message)
		case p != nil && c.Error == nil:
			t.Errorf("%s: refused: %s", c.Name, p.Message)
		case p != nil && (p.Code != c.Error.Code || p.Message != c.Error.Message || p.Status != http.StatusBadRequest):
			t.Errorf("%s: got %d %s %q, want %s %q", c.Name, p.Status, p.Code, p.Message, c.Error.Code, c.Error.Message)
		}
	}
}

func TestRefusesWhatsTooBig(t *testing.T) {
	long := strings.Repeat("x", maxRequestBytes)
	if _, p := parseRequest([]byte(`{"language":"python","source":"` + long + `"}`)); p == nil || p.Status != http.StatusRequestEntityTooLarge || p.Code != "request_too_large" {
		t.Errorf("got %+v", p)
	}
	for _, field := range []string{
		`"env":{"A":"` + long[:maxEnvBytes] + `"}`,
		`"runCommand":"` + long[:maxCommandBytes+1] + `"`,
		`"sourceFile":"` + long[:65] + `"`,
	} {
		if _, p := parseRequest([]byte(`{"language":"python","source":"x",` + field + `}`)); p == nil || p.Code != "invalid_request" {
			t.Errorf("%s: got %+v", field[:20], p)
		}
	}
}

func TestReadsARequest(t *testing.T) {
	req, p := parseRequest([]byte(`{"language":"cpp","source":"a","stdin":"b","limits":{"cpuSeconds":1,"outputKb":4},"env":{"C":"d"},"sourceFile":"e.cpp","compileCommand":"f","runCommand":"g"}`))
	if p != nil {
		t.Fatal(p.Message)
	}
	if req.Language != "cpp" || req.Source != "a" || req.Stdin != "b" || req.Env["C"] != "d" || req.SourceFile != "e.cpp" || req.CompileCommand != "f" || req.RunCommand != "g" {
		t.Fatalf("got %+v", req)
	}
	if req.Limits != (runner.Limits{CPUSeconds: 1, OutputKb: 4}) {
		t.Fatalf("limits %+v", req.Limits)
	}
}

func TestFillsInTheLanguagesDefaults(t *testing.T) {
	language := shell("make")
	language.Env = map[string]string{"A": "1", "B": "1"}
	language.CompileMemoryKb = 512000

	j := plan(language, &Request{Source: "x", Env: map[string]string{"B": "2"}})

	if j.sourceFile != "main.sh" || j.compile != "make" || j.run != "sh main.sh" {
		t.Fatalf("got %+v", j)
	}
	if j.env["A"] != "1" || j.env["B"] != "2" {
		t.Fatalf("env %v", j.env)
	}
	if j.limits != language.Limits {
		t.Fatalf("limits %+v", j.limits)
	}
	if j.containerMemoryKb() != 512000+agentMemoryKb {
		t.Fatalf("the compiler's memory should win: %d", j.containerMemoryKb())
	}
	if j.longest() != time.Duration(compileSeconds+3+15)*time.Second {
		t.Fatalf("longest %s", j.longest())
	}

	j = plan(language, &Request{Source: "x", SourceFile: "Prog.sh", CompileCommand: "true", RunCommand: "sh Prog.sh", Limits: runner.Limits{CPUSeconds: 9}})
	if j.sourceFile != "Prog.sh" || j.compile != "true" || j.run != "sh Prog.sh" || j.limits.CPUSeconds != 9 {
		t.Fatalf("the request's settings should win: %+v", j)
	}
}
