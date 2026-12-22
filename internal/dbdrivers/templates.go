package dbdrivers

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// This build-time manifest is imported by the SQL editor as well. Do not use
// metadata returned by a controller to decide which protocol a JAR may open.
//
//go:embed templates.json
var templateFile []byte

type protocol struct {
	TLS, File, RequiredDatabase bool
	Options                     []string
	OptionsFrom                 string
}

type engineTemplate struct {
	ID, Protocol, Dialect, Worker string
	Analytical                    bool
	Drivers                       []family
	Compatibility                 map[string]struct{ Dialect string }
}

type sqlSyntax struct {
	Namespace, Quote string
}

type registry struct {
	Protocols map[string]protocol
	Dialects  map[string]sqlSyntax
	Engines   []engineTemplate
	byID      map[string]engineTemplate
}

var templates, families = readTemplates()

func readTemplates() (registry, []family) {
	var r registry
	if err := json.Unmarshal(templateFile, &r); err != nil {
		panic(err)
	}
	r.byID = make(map[string]engineTemplate)
	var list []family
	for _, e := range r.Engines {
		_, supported := r.Protocols[e.Protocol]
		if e.ID == "" || r.byID[e.ID].ID != "" || !supported || r.Dialects[e.Dialect].Namespace == "" || (len(e.Drivers) == 0) != (e.ID == "generic") {
			panic(fmt.Sprintf("invalid JDBC template %q", e.ID))
		}
		r.byID[e.ID] = e
		for _, f := range e.Drivers {
			f.engine = e.ID
			if f.Protocol == "" {
				f.Protocol = e.Protocol
			}
			p, ok := r.Protocols[f.Protocol]
			if !ok || p.File != r.Protocols[e.Protocol].File || p.File != (f.Port == 0) || p.File && f.Protocol != e.ID ||
				f.Class == "" || !strings.HasPrefix(f.Prefix, "jdbc:") || len(f.Versions) == 0 {
				panic(fmt.Sprintf("invalid driver in JDBC template %q", e.ID))
			}
			list = append(list, f)
		}
	}
	for _, e := range r.Engines {
		if e.Worker != "" && (r.byID[e.Worker].ID == "" || r.Protocols[r.byID[e.Worker].Protocol].File) {
			panic(fmt.Sprintf("invalid JDBC worker for %q", e.ID))
		}
	}
	return r, list
}

// ProfileEngine resolves a generic picker selection before applying file
// policy, option validation or SQL dialect rules. The executor still verifies
// the driver ID against its own catalog and checks the resulting engine.
func ProfileEngine(engine, driverID string) string {
	if engine != "generic" {
		return engine
	}
	id, version, ok := strings.Cut(driverID, "@")
	if !ok || !versionPattern.MatchString(version) || templates.byID[id].ID == "" {
		return ""
	}
	return id
}

func FileEngine(engine string) bool {
	return templates.Protocols[templates.byID[engine].Protocol].File
}

func WorkerEngine(engine string) string {
	if worker := templates.byID[engine].Worker; worker != "" {
		return worker
	}
	return engine
}

func Analytical(engine string) bool { return templates.byID[engine].Analytical }

func Identifiers(engine, compatibility string) (namespace, quote string) {
	e := templates.byID[engine]
	key := e.Dialect
	if mode, ok := e.Compatibility[strings.ToUpper(compatibility)]; ok {
		key = mode.Dialect
	}
	syntax, ok := templates.Dialects[key]
	if !ok {
		syntax = templates.Dialects["sql"]
	}
	return syntax.Namespace, syntax.Quote
}

// A saved offline profile may not know which protocol a custom driver uses.
// The executor repeats this check with the resolved protocol before opening.
func optionNames(d Driver) []string {
	var names []string
	for _, f := range families {
		if d.Engine != f.engine || (d.URLPrefix != "" && f.Prefix != d.URLPrefix) {
			continue
		}
		p := templates.Protocols[f.Protocol]
		if p.OptionsFrom != "" {
			p = templates.Protocols[p.OptionsFrom]
		}
		for _, key := range p.Options {
			if !slices.Contains(names, key) {
				names = append(names, key)
			}
		}
	}
	return names
}
