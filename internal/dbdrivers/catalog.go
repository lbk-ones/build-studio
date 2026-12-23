package dbdrivers

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

// Only this build-time lockfile supplies network coordinates. An Agent cannot
// be told to download a different artifact by a controller or local.json.
//
//go:embed artifacts.json
var lockfile []byte

type artifact struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`

	coordinate string // group:artifact:version[:classifier] for Maven Central
	local      string // filename for a locally supplied JAR
}

func (a artifact) filename() string {
	if a.local != "" {
		return a.local
	}
	return a.SHA256 + ".jar"
}

func (a artifact) path() string {
	parts := strings.Split(a.coordinate, ":")
	return strings.ReplaceAll(parts[0], ".", "/") + "/" + parts[1] + "/" + parts[2] + "/" + strings.Join(parts[1:], "-") + ".jar"
}

type entry struct {
	Driver
	files []artifact
}

// A driver's protocol may override the engine default (e.g. Doris Flight SQL).
type family struct {
	engine                                                  string
	Name, Class, Prefix, Protocol, Kind, Detail, Coordinate string
	Port                                                    int
	Versions                                                []string
	RequiredJava                                            map[string]int
}

func (f family) dependencies(version string) []string {
	main := f.Coordinate + ":" + version
	switch f.Coordinate {
	case "org.apache.hive:hive-jdbc":
		return []string{main + ":standalone"}
	case "org.postgresql:postgresql":
		if version == "42.5.7" {
			return []string{main, "org.checkerframework:checker-qual:3.5.0"}
		}
		return []string{main, "org.checkerframework:checker-qual:3.55.1"}
	case "com.clickhouse:clickhouse-jdbc":
		return []string{main + ":all", "org.slf4j:slf4j-api:2.0.20", "org.slf4j:slf4j-nop:2.0.20"}
	case "com.mysql:mysql-connector-j", "com.starrocks:starrocks-connector-j":
		protobuf := "4.37.1"
		if version == "8.4.0" {
			protobuf = "3.25.9"
		}
		return []string{main, "com.google.protobuf:protobuf-java:" + protobuf}
	}
	return []string{main}
}

var builtin = buildCatalog()

func buildCatalog() []entry {
	var locked map[string]artifact
	if err := json.Unmarshal(lockfile, &locked); err != nil {
		panic(err)
	}
	var entries []entry
	for _, family := range families {
		for _, version := range family.Versions {
			e := entry{Driver: Driver{
				ID: family.engine + "@" + version, Engine: family.engine, Name: family.Name,
				Version: version, Class: family.Class, URLPrefix: family.Prefix,
				Kind: family.Kind, Port: family.Port, Detail: family.Detail,
				RequiredJava: max(17, family.RequiredJava[version]),
			}}
			if NativeEngine(e.Engine) {
				e.Installed = true
				e.RequiredJava = 0
				entries = append(entries, e)
				continue
			}
			for _, coord := range family.dependencies(version) {
				file, ok := locked[coord]
				if !ok {
					panic(fmt.Sprintf("missing JDBC artifact %q", coord))
				}
				file.coordinate = coord
				e.Size += file.Size
				e.files = append(e.files, file)
			}
			entries = append(entries, e)
		}
	}
	return entries
}

func Builtins() []Driver {
	list := make([]Driver, len(builtin))
	for i := range builtin {
		list[i] = builtin[i].Driver
		list[i].OptionNames = optionNames(list[i])
	}
	return list
}
