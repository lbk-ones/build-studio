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
