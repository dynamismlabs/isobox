package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"runner"
)

// Request is one program to run: the body of POST /v1/run (docs/api.md).
// Cloudflare's Worker checks requests too, before it starts a container
// (cloudflare/src/request.ts); testdata/requests.json holds both to the same
// rules.
type Request struct {
	Language string
	Source   string
	Stdin    string
	Limits   runner.Limits
	Env      map[string]string
	// Replace the language's own settings, for a caller whose programs need
	// other flags or a different file name. A program can run any command in
	// its sandbox anyway, so these grant nothing new.
	SourceFile     string
	CompileCommand string
	RunCommand     string
}

// Problem is why a request got no result. Code is for programs and never
// changes meaning; Message is for people.
type Problem struct {
	Status  int    `json:"-"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func problem(status int, code, message string, args ...interface{}) *Problem {
	return &Problem{status, code, fmt.Sprintf(message, args...)}
}

func invalid(message string, args ...interface{}) *Problem {
	return problem(http.StatusBadRequest, "invalid_request", message, args...)
}

// The runner itself failed, not the program: sending the run again is safe
func runnerError(message string, args ...interface{}) *Problem {
	return problem(http.StatusBadGateway, "runner_error", message, args...)
}

const (
	maxRequestBytes = 8 << 20
	// Both travel as arguments of a process, which the kernel caps
	maxEnvBytes     = 64 << 10
	maxCommandBytes = 8 << 10
	agentMemoryKb   = 128 << 10
)

var (
	requestFields = []string{"language", "source", "stdin", "limits", "env", "sourceFile", "compileCommand", "runCommand"}
	limitNames    = []string{"cpuSeconds", "wallSeconds", "memoryKb", "outputKb"}

	// No folders, and nothing hidden
	fileName     = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,63}$`)
	variableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// The fields of a JSON object. A null is a field left out.
func objectFields(data []byte) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || fields == nil {
		return nil, false
	}
	for name, value := range fields {
		if bytes.Equal(value, []byte("null")) {
			delete(fields, name)
		}
	}
	return fields, true
}

// The first field, alphabetically, that isn't one of the names
func unknownField(fields map[string]json.RawMessage, names []string) (string, bool) {
	unknown := []string{}
	for field := range fields {
		known := false
		for _, name := range names {
			known = known || field == name
		}
		if !known {
			unknown = append(unknown, field)
		}
	}
	sort.Strings(unknown)
	if len(unknown) == 0 {
		return "", false
	}
	return unknown[0], true
}

func languageIDs() string {
	ids := []string{}
	for _, language := range runner.All() {
		ids = append(ids, language.ID)
	}
	return strings.Join(ids, ", ")
}

// parseRequest reads and checks a request, strictly: a field it doesn't know
// is a mistake in the caller's code, and ignoring it would hide that.
func parseRequest(body []byte) (*Request, *Problem) {
	if len(body) > maxRequestBytes {
		return nil, problem(http.StatusRequestEntityTooLarge, "request_too_large", "The request can be at most 8 MB")
	}
	fields, ok := objectFields(body)
	if !ok {
		return nil, invalid("The body must be a JSON object")
	}
	if name, found := unknownField(fields, requestFields); found {
		return nil, invalid("Unknown field: %s. The fields are %s", name, strings.Join(requestFields, ", "))
	}

	req := &Request{Env: map[string]string{}}
	texts := []struct {
		name  string
		value *string
	}{
		{"language", &req.Language},
		{"source", &req.Source},
		{"stdin", &req.Stdin},
		{"sourceFile", &req.SourceFile},
		{"compileCommand", &req.CompileCommand},
		{"runCommand", &req.RunCommand},
	}
	for _, text := range texts {
		if raw, given := fields[text.name]; given && json.Unmarshal(raw, text.value) != nil {
			return nil, invalid("%s must be a string", text.name)
		}
	}

	if req.Language == "" {
		return nil, invalid("language is required")
	}
	if runner.Lookup(req.Language) == nil {
		return nil, problem(http.StatusBadRequest, "unknown_language", "language must be one of %s", languageIDs())
	}
	if req.Source == "" {
		return nil, invalid("source is required")
	}
	if _, given := fields["sourceFile"]; given && !fileName.MatchString(req.SourceFile) {
		return nil, invalid("sourceFile must be a plain file name of at most 64 letters, digits, dots, dashes and underscores")
	}
	for _, name := range []string{"compileCommand", "runCommand"} {
		command := req.CompileCommand
		if name == "runCommand" {
			command = req.RunCommand
		}
		if _, given := fields[name]; given && (command == "" || len(command) > maxCommandBytes || strings.Contains(command, "\x00")) {
			return nil, invalid("%s must be a command of at most 8 KB", name)
		}
	}

	if raw, given := fields["limits"]; given {
		if p := parseLimits(raw, &req.Limits); p != nil {
			return nil, p
		}
	}
	if raw, given := fields["env"]; given {
		if p := parseEnv(raw, req.Env); p != nil {
			return nil, p
		}
	}
	return req, nil
}

func parseLimits(raw json.RawMessage, limits *runner.Limits) *Problem {
	fields, ok := objectFields(raw)
	if !ok {
		return invalid("limits must be an object")
	}
	if name, found := unknownField(fields, limitNames); found {
		return invalid("Unknown limit: %s. The limits are %s", name, strings.Join(limitNames, ", "))
	}
	most := runner.MaxLimits()
	for _, limit := range []struct {
		name  string
		value *int
		max   int
	}{
		{"cpuSeconds", &limits.CPUSeconds, most.CPUSeconds},
		{"wallSeconds", &limits.WallSeconds, most.WallSeconds},
		{"memoryKb", &limits.MemoryKb, most.MemoryKb},
		{"outputKb", &limits.OutputKb, most.OutputKb},
	} {
		given, ok := fields[limit.name]
		if !ok {
			continue
		}
		var n float64
		if err := json.Unmarshal(given, &n); err != nil || n != float64(int(n)) || n < 1 || n > float64(limit.max) {
			return invalid("limits.%s must be a whole number from 1 to %d", limit.name, limit.max)
		}
		*limit.value = int(n)
	}
	return nil
}

func parseEnv(raw json.RawMessage, env map[string]string) *Problem {
	fields, ok := objectFields(raw)
	if !ok {
		return invalid("env must be an object of strings")
	}
	size := 0
	for name, value := range fields {
		if !variableName.MatchString(name) {
			return invalid("env has a bad name: %s. Names are letters, digits and underscores, and don't start with a digit", name)
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil || strings.Contains(text, "\x00") {
			return invalid("env must be an object of strings")
		}
		env[name] = text
		size += len(name) + len(text)
	}
	if size > maxEnvBytes {
		return invalid("env can be at most 64 KB")
	}
	return nil
}

// job is a request with the language's defaults filled in
type job struct {
	language   *runner.Language
	source     string
	stdin      string
	sourceFile string
	compile    string
	run        string
	env        map[string]string
	limits     runner.Limits
}

func orText(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func orNumber(value, fallback int) int {
	if value > 0 {
		return value
	}
	return fallback
}

func plan(language *runner.Language, req *Request) *job {
	j := &job{
		language:   language,
		source:     req.Source,
		stdin:      req.Stdin,
		sourceFile: orText(req.SourceFile, language.SourceFile),
		compile:    orText(req.CompileCommand, language.Compile),
		run:        orText(req.RunCommand, language.Run),
		env:        map[string]string{},
		limits: runner.Limits{
			CPUSeconds:  orNumber(req.Limits.CPUSeconds, language.Limits.CPUSeconds),
			WallSeconds: orNumber(req.Limits.WallSeconds, language.Limits.WallSeconds),
			MemoryKb:    orNumber(req.Limits.MemoryKb, language.Limits.MemoryKb),
			OutputKb:    orNumber(req.Limits.OutputKb, language.Limits.OutputKb),
		},
	}
	for name, value := range language.Env {
		j.env[name] = value
	}
	for name, value := range req.Env {
		j.env[name] = value
	}
	return j
}

// The memory the run's container needs: the program's limit, or the
// compiler's when that's more, with room for the agent, so that a program
// meets its own limit before it meets the container's
func (j *job) containerMemoryKb() int {
	return max(j.language.CompileMemoryKb, j.limits.MemoryKb) + agentMemoryKb
}

// The longest the whole run can take: compiling, running, and a margin
func (j *job) longest() time.Duration {
	return time.Duration(compileSeconds+j.limits.WallSeconds+15) * time.Second
}
