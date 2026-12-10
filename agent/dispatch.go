package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"runner"
)

// dispatch serves POST /v1/run on a Docker host, starting a fresh, locked-down
// container of the language's image for each run. With -runtime runsc the
// containers run under gVisor, which a public server should use: plain
// containers share the host's kernel.
func dispatch(args []string) {
	flags := flag.NewFlagSet("dispatch", flag.ExitOnError)
	addr := flags.String("addr", ":8787", "listen address")
	imagesFile := flags.String("images", "images.json", `JSON object of language to image, e.g. {"java": "runner/java:..."} (scripts/images.js writes it)`)
	containerRuntime := flags.String("runtime", "", "docker runtime for the run containers, e.g. runsc for gVisor")
	concurrency := flags.Int("concurrency", runtime.NumCPU(), "runs at a time")
	flags.Parse(args)

	images := map[string]string{}
	data, err := os.ReadFile(*imagesFile)
	if err != nil {
		log.Fatalf("can't read %s: %v", *imagesFile, err)
	}
	if err := json.Unmarshal(data, &images); err != nil {
		log.Fatalf("can't parse %s: %v", *imagesFile, err)
	}

	secret := os.Getenv("RUNNER_SERVICE_SECRET")
	if secret == "" {
		log.Fatal("RUNNER_SERVICE_SECRET must be set")
	}

	run := func(ctx context.Context, j *job, body []byte) (*Result, error) {
		return runInContainer(ctx, images[j.language.ID], *containerRuntime, j, body)
	}
	log.Printf("runner-agent dispatching on %s for %d languages", *addr, len(images))
	log.Fatal(http.ListenAndServe(*addr, dispatchHandler(images, secret, *concurrency, run)))
}

// dispatchHandler is the API: it checks each request, and has `run` run it
func dispatchHandler(images map[string]string, secret string, concurrency int, run func(context.Context, *job, []byte) (*Result, error)) http.Handler {
	served := []*runner.Language{}
	for _, language := range runner.All() {
		if images[language.ID] != "" {
			served = append(served, language)
		}
	}
	slots := make(chan struct{}, concurrency)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	})
	mux.HandleFunc("GET /v1/languages", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, languageList(served))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeProblem(w, errNotFound)
	})
	mux.HandleFunc("POST /v1/run", func(w http.ResponseWriter, r *http.Request) {
		if !authorized(r, secret) {
			writeProblem(w, errUnauthorized)
			return
		}
		body, p := readBody(w, r)
		if p != nil {
			writeProblem(w, p)
			return
		}
		req, p := parseRequest(body)
		if p != nil {
			writeProblem(w, p)
			return
		}
		if images[req.Language] == "" {
			writeProblem(w, problem(http.StatusBadRequest, "unknown_language", "This host has no image for %s", req.Language))
			return
		}

		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-r.Context().Done():
			return
		}

		result, err := run(r.Context(), plan(runner.Lookup(req.Language), req), body)
		if err != nil {
			writeProblem(w, runnerError("The run's container failed: %v", err))
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	return mux
}

// dockerArgs locks the container down: no network, a read-only filesystem
// apart from /tmp, nobody, no capabilities, and limits on CPU, memory and
// processes.
func dockerArgs(name, image, containerRuntime string, memoryKb int) []string {
	if memoryKb <= 0 {
		memoryKb = 512000
	}
	memory := strconv.Itoa(memoryKb) + "k"
	args := []string{
		"run", "--rm", "-i",
		"--pull", "never",
		"--name", name,
		"--network", "none",
		"--cpus", "1",
		"--memory", memory,
		"--memory-swap", memory,
		"--pids-limit", "256",
		"--read-only",
		"--tmpfs", "/tmp:rw,exec,size=512m",
		"--user", "65534:65534",
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
	}
	if containerRuntime != "" {
		args = append(args, "--runtime", containerRuntime)
	}
	return append(args, "--entrypoint", "/usr/local/bin/runner-agent", image, "once")
}

func runInContainer(ctx context.Context, image, containerRuntime string, j *job, body []byte) (*Result, error) {
	id := make([]byte, 8)
	rand.Read(id)
	name := "run-" + hex.EncodeToString(id)

	// The agent inside enforces the run's own limits; this covers starting
	// the container too
	ctx, cancel := context.WithTimeout(ctx, j.longest()+30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "docker", dockerArgs(name, image, containerRuntime, j.containerMemoryKb())...)
	cmd.Stdin = bytes.NewReader(body)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	if ctx.Err() != nil {
		exec.Command("docker", "rm", "--force", name).Run()
	}

	var answer struct {
		Result
		Error *Problem `json:"error"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &answer); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" && runErr != nil {
			message = runErr.Error()
		}
		return nil, errors.New(truncate(message, 500))
	}
	if answer.Error != nil {
		return nil, errors.New(answer.Error.Message)
	}
	return &answer.Result, nil
}

func truncate(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return text[:n] + "…"
}
