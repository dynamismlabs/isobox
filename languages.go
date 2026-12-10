// Package runner holds the language table (languages.json), which the agent
// embeds, the Cloudflare Worker imports and the image scripts read: one place
// to add or change a language.
package runner

import (
	_ "embed"
	"encoding/json"
	"sort"
)

//go:embed languages.json
var languagesJSON []byte

// Limits on one run. In a request, zero means the language's default.
type Limits struct {
	CPUSeconds  int `json:"cpuSeconds,omitempty"`
	WallSeconds int `json:"wallSeconds,omitempty"`
	MemoryKb    int `json:"memoryKb,omitempty"`
	OutputKb    int `json:"outputKb,omitempty"`
}

// Language is one entry of languages.json: its image and how a program in it
// compiles and runs.
type Language struct {
	ID         string            `json:"id"`
	Name       string            `json:"name"`
	Version    string            `json:"version"`
	Image      string            `json:"image"`
	Build      string            `json:"build,omitempty"`
	SourceFile string            `json:"sourceFile"`
	Compile    string            `json:"compile,omitempty"`
	Run        string            `json:"run"`
	Env        map[string]string `json:"env,omitempty"`
	// A compiler that needs more memory than programs get gets this much for
	// the whole run (the run's container has one memory limit)
	CompileMemoryKb int    `json:"compileMemoryKb,omitempty"`
	Limits          Limits `json:"limits"`
	Hello           string `json:"hello"`
}

type table struct {
	Release int `json:"release"`
	// The output limit of a language that doesn't set its own
	DefaultOutputKb int `json:"defaultOutputKb"`
	// The most a request may ask for
	MaxLimits Limits               `json:"maxLimits"`
	Languages map[string]*Language `json:"languages"`
}

var languages = func() table {
	var t table
	if err := json.Unmarshal(languagesJSON, &t); err != nil {
		panic("languages.json: " + err.Error())
	}
	for id, language := range t.Languages {
		language.ID = id
		if language.Limits.OutputKb == 0 {
			language.Limits.OutputKb = t.DefaultOutputKb
		}
	}
	return t
}()

// Release is bumped whenever the agent changes, and is part of every image tag
func Release() int { return languages.Release }

// MaxLimits is the most a request may ask for
func MaxLimits() Limits { return languages.MaxLimits }

// Lookup returns a language by its id (python, cpp...), or nil
func Lookup(id string) *Language { return languages.Languages[id] }

// All returns every language, sorted by id
func All() []*Language {
	all := make([]*Language, 0, len(languages.Languages))
	for _, language := range languages.Languages {
		all = append(all, language)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	return all
}
