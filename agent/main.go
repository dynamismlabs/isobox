// Command runner-agent compiles and runs untrusted programs. It ships in every
// language image (images/Dockerfile.agent), which sets RUNNER_LANGUAGE, and
// has three modes:
//
//	serve     HTTP inside a language container: POST /v1/run runs one program.
//	          Cloudflare Containers uses this, one container per run.
//	once      Reads one request on stdin and writes the response to stdout,
//	          for a host that starts a fresh container per run.
//	dispatch  HTTP on a Docker host: POST /v1/run starts a fresh container of
//	          the language's image in "once" mode, under gVisor if asked. A
//	          VPS uses this.
//
// Callers speak the same API to all of them (docs/api.md), so moving from one
// host to another changes only the URL.
package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"

	"runner"
)

// Where a container that has its machine to itself caps the program's
// processes. docker run's --pids-limit does it in "once" mode.
const maxProcesses = 256

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: runner-agent serve|once|dispatch [flags]")
		os.Exit(2)
	}

	switch os.Args[1] {
	case "serve":
		reserveThreads()
		serve(os.Args[2:])
	case "once":
		reserveThreads()
		os.Exit(once(os.Stdin, os.Stdout))
	case "dispatch":
		dispatch(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown mode %q\n", os.Args[1])
		os.Exit(2)
	}
}

// reserveThreads starts the threads the agent may need later. A fork bomb uses
// up the container's processes, and Go's runtime dies when it can't start a
// thread, taking the run's result with it. Go keeps the threads it has.
func reserveThreads() {
	const threads = 16
	var started, ended sync.WaitGroup
	release := make(chan struct{})
	started.Add(threads)
	ended.Add(threads)
	for i := 0; i < threads; i++ {
		go func() {
			defer ended.Done()
			// A goroutine that has a thread to itself makes Go start one
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			started.Done()
			<-release
		}()
	}
	started.Wait()
	close(release)
	ended.Wait()
}

// The language of the image the agent is in
func imageLanguage() *runner.Language {
	return runner.Lookup(os.Getenv("RUNNER_LANGUAGE"))
}

func writeValue(out io.Writer, value interface{}) {
	encoder := json.NewEncoder(out)
	// Programs print < and & more than anyone embeds this in HTML
	encoder.SetEscapeHTML(false)
	encoder.Encode(value)
}

// What a request that got no result is answered with
type failure struct {
	Error *Problem `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, value interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	writeValue(w, value)
}

func writeProblem(w http.ResponseWriter, p *Problem) {
	writeJSON(w, p.Status, failure{p})
}

var (
	errNotFound     = problem(http.StatusNotFound, "not_found", "Nothing is here. POST /v1/run runs a program, and GET /v1/languages lists the languages")
	errUnauthorized = problem(http.StatusUnauthorized, "unauthorized", "Send your key in the Authorization header: Bearer <key>")
)

func once(in io.Reader, out io.Writer) int {
	body, err := io.ReadAll(io.LimitReader(in, maxRequestBytes+1))
	if err != nil {
		writeValue(out, failure{invalid("The request couldn't be read: %v", err)})
		return 1
	}
	j, p := jobHere(imageLanguage(), body)
	if p != nil {
		writeValue(out, failure{p})
		return 1
	}
	result, err := execute(context.Background(), j, 0)
	if err != nil {
		writeValue(out, failure{runnerError("The runner failed: %v", err)})
		return 1
	}
	writeValue(out, result)
	return 0
}

// The job in a request, for a container of one language
func jobHere(language *runner.Language, body []byte) (*job, *Problem) {
	req, p := parseRequest(body)
	if p != nil {
		return nil, p
	}
	if language == nil || req.Language != language.ID {
		return nil, problem(http.StatusBadRequest, "unknown_language", "This container doesn't run %s", req.Language)
	}
	return plan(language, req), nil
}

// authorized checks "Authorization: Bearer <secret>" in constant time. An
// empty secret allows everything (the container behind a Worker).
func authorized(r *http.Request, secret string) bool {
	if secret == "" {
		return true
	}
	given := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return subtle.ConstantTimeCompare([]byte(given), []byte(secret)) == 1
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, *Problem) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		return nil, problem(http.StatusRequestEntityTooLarge, "request_too_large", "The request can be at most 8 MB")
	}
	if err != nil {
		return nil, invalid("The request couldn't be read: %v", err)
	}
	return body, nil
}

// What GET /v1/languages lists about each language: enough to write a program
// for it, but not how the images are built
type languageInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Version    string `json:"version"`
	SourceFile string `json:"sourceFile"`
	// Null when the language doesn't compile
	CompileCommand *string       `json:"compileCommand"`
	RunCommand     string        `json:"runCommand"`
	Limits         runner.Limits `json:"limits"`
	Hello          string        `json:"hello"`
}

func languageList(languages []*runner.Language) map[string][]languageInfo {
	list := []languageInfo{}
	for _, l := range languages {
		info := languageInfo{l.ID, l.Name, l.Version, l.SourceFile, nil, l.Run, l.Limits, l.Hello}
		if l.Compile != "" {
			info.CompileCommand = &l.Compile
		}
		list = append(list, info)
	}
	return map[string][]languageInfo{"languages": list}
}

// serveHandler runs programs over HTTP. By default it serves one run and then
// refuses more: on Cloudflare each container is for one run, and nothing the
// program left behind may see the next one.
func serveHandler(language *runner.Language, secret string, maxRuns int) http.Handler {
	var mu sync.Mutex
	runs := 0

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			// Health checks, including Cloudflare's startup ping
			w.Write([]byte("ok"))
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/run" {
			writeProblem(w, errNotFound)
			return
		}
		if !authorized(r, secret) {
			writeProblem(w, errUnauthorized)
			return
		}
		body, p := readBody(w, r)
		if p != nil {
			writeProblem(w, p)
			return
		}
		j, p := jobHere(language, body)
		if p != nil {
			writeProblem(w, p)
			return
		}

		// One run at a time, and no more than maxRuns
		mu.Lock()
		defer mu.Unlock()
		if maxRuns > 0 && runs >= maxRuns {
			writeProblem(w, runnerError("This container has already run its program"))
			return
		}
		runs++
		result, err := execute(r.Context(), j, maxProcesses)
		if err != nil {
			writeProblem(w, runnerError("The runner failed: %v", err))
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}

func serve(args []string) {
	flags := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := flags.String("addr", ":8080", "listen address")
	maxRuns := flags.Int("max-runs", 1, "runs to serve before refusing more (0: no limit, for local testing)")
	flags.Parse(args)

	language := imageLanguage()
	if language == nil {
		log.Fatalf("RUNNER_LANGUAGE must name a language in languages.json, not %q", os.Getenv("RUNNER_LANGUAGE"))
	}
	log.Printf("runner-agent serving %s on %s", language.ID, *addr)
	log.Fatal(http.ListenAndServe(*addr, serveHandler(language, os.Getenv("RUNNER_AGENT_SECRET"), *maxRuns)))
}
