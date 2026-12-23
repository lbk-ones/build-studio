package dbdrivers

import (
	"slices"
	"testing"
)

func TestTemplateCatalog(t *testing.T) {
	for id, policy := range templates.Protocols {
		if policy.OptionsFrom != "" {
			base, ok := templates.Protocols[policy.OptionsFrom]
			if !ok || len(base.Options) == 0 || len(policy.Options) != 0 {
				t.Errorf("invalid option reference for %q", id)
			}
		}
	}
	for _, d := range Builtins() {
		if NativeEngine(d.Engine) {
			if ProfileEngine("generic", d.ID) != "" {
				t.Errorf("built-in protocol %s exposed as JDBC", d.ID)
			}
			continue
		}
		if actual := ProfileEngine("generic", d.ID); actual != d.Engine || FileEngine(actual) != (d.Port == 0) {
			t.Errorf("%s resolved to %q", d.ID, actual)
		}
		namespace, quote := Identifiers(d.Engine, "")
		if !slices.Contains([]string{"catalog", "schema", "both"}, namespace) || !slices.Contains([]string{"\"", "`", "["}, quote) {
			t.Errorf("%s has invalid identifier rules", d.ID)
		}
		for _, name := range d.OptionNames {
			if !slices.Contains(optionNames(Driver{Engine: d.Engine}), name) {
				t.Errorf("offline profile cannot save %s.%s", d.ID, name)
			}
		}
	}
}

func TestGenericProfileEngine(t *testing.T) {
	for id, want := range map[string]string{
		"generic@demo.1": "generic", "postgresql@custom": "postgresql", "sqlserver@12.10.2.jre11": "sqlserver",
		"@version": "", "other@1": "", "mysql": "", "sqlite@": "", "mysql@x@1": "",
	} {
		if got := ProfileEngine("generic", id); got != want {
			t.Errorf("%q: got %q, want %q", id, got, want)
		}
	}
	if ProfileEngine("mysql", "sqlite@1") != "mysql" {
		t.Fatal("mismatched explicit engine silently changed")
	}
	if namespace, quote := Identifiers("gaussdb", "B"); namespace != "schema" || quote != "`" {
		t.Fatal("lost compatibility override")
	}
	if namespace, quote := Identifiers("generic", ""); namespace != "schema" || quote != "\"" {
		t.Fatal("nonstandard generic identifier rules")
	}
}

func TestMetadataTemplates(t *testing.T) {
	for _, engine := range templates.Engines {
		model := MetadataTemplate(engine.ID)
		for i, kind := range model.Kinds {
			if kind == "" || slices.Contains(model.Kinds[:i], kind) {
				t.Errorf("%s has invalid object kinds %q", engine.ID, model.Kinds)
			}
		}
		for kind, category := range model.Globals {
			if !slices.Contains(model.Kinds, kind) || !slices.Contains([]string{"database", "server", "storage"}, category) {
				t.Errorf("%s has invalid global object %q (%s)", engine.ID, kind, category)
			}
		}
		var fields []string
		for _, level := range model.Namespaces {
			if level.Kind == "" || level.Selectable && (slices.Contains(fields, level.Field) ||
				level.Field != "catalog" && level.Field != "schema") {
				t.Errorf("%s has invalid level %+v", engine.ID, level)
			}
			fields = append(fields, level.Field)
		}
	}
	// Discovery prunes the working copy for one connection only.
	first := MetadataTemplate("postgresql")
	first.Namespaces[0].Kind = "changed"
	first.Kinds[0] = "changed"
	delete(first.Globals, "ROLE")
	second := MetadataTemplate("postgresql")
	if second.Namespaces[0].Kind != "DATABASE" || second.Kinds[0] != "TABLE" || second.Globals["ROLE"] != "server" {
		t.Fatal("connection discovery mutated the shared manifest")
	}
}
