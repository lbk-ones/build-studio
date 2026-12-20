package dbfile

import (
	"bytes"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	for _, opt := range []Options{{Format: "json"}, {Format: "csv", Header: true}, {Format: "csv", Delimiter: ";"}, {Format: "csv", Header: true, Delimiter: "\t"}} {
		var output bytes.Buffer
		names := []string{"记录ID", "Text", "quoted \"name\""}
		rows := [][]*string{
			{new("9007199254740993"), nil, new("")},
			{new("9999.0000000000000001"), new("换行\n引号\" ; ,\t"), new("\\N")},
			{new("-99"), new("\\\\N"), new("0x01ff")},
		}
		w, err := NewWriter(&output, names, opt)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if err := w.Write(row); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Finish(); err != nil {
			t.Fatal(err)
		}
		r, err := NewReader(&output, opt)
		if err != nil {
			t.Fatal(err)
		}
		if (opt.Format == "json" || opt.Header) && !reflect.DeepEqual(r.Columns, names) {
			t.Fatal("header did not match")
		}
		for i, want := range rows {
			got, err := r.Read()
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("format %v row %d: %v %v", opt, i, got, err)
			}
		}
		if _, err = r.Read(); err != io.EOF {
			t.Fatal("expected EOF", err)
		}
	}
}

func TestJSONColumnOrderAndExactNumbers(t *testing.T) {
	r, err := NewReader(strings.NewReader(`[{"k":200000000000000001,"a":null,"b":false},{"b":true,"k":-0.00123456789,"a":"X"}]`), Options{Format: "json"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range [][]*string{{new("200000000000000001"), nil, new("false")}, {new("-0.00123456789"), new("X"), new("true")}} {
		got, err := r.Read()
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("unexpected row: %#v %v", got, err)
		}
	}
}

func TestInvalidImport(t *testing.T) {
	for _, input := range []string{`[]`, `[{}]`, `null`, `[{"a":1,"a":2}]`, `[{"x":{} }]`, `[{"a":1},{"b":1}]`,
		`[{"a":1,"b":2},{"a":3}]`, `[{"a":1}] unexpected`, `[{"a":"x"}`, `[{"a":1},null]`, `[{"a":1},]`,
		`[{"a":"` + strings.Repeat("a", 4<<20) + `"}]`,
	} {
		reader, err := NewReader(strings.NewReader(input), Options{Format: "json"})
		for err == nil {
			_, err = reader.Read()
		}
		if err == io.EOF {
			t.Errorf("accepted malformed JSON %.100q", input)
		}
	}
	for _, input := range []string{"", "a,b\n1\n", "\"bad\n", "\xff\xfeA\n", strings.Repeat("a", 4<<20)} {
		reader, err := NewReader(strings.NewReader(input), Options{Format: "csv", Header: true})
		for err == nil {
			_, err = reader.Read()
		}
		if err == io.EOF {
			t.Errorf("accepted malformed CSV %.100q", input)
		}
	}
}

func TestOutputGuards(t *testing.T) {
	if _, err := NewWriter(io.Discard, []string{"x", "x"}, Options{Format: "json"}); err == nil {
		t.Fatal("ambiguous JSON")
	}
	if _, err := NewWriter(io.Discard, []string{"x"}, Options{Format: "csv", Delimiter: "/"}); err == nil {
		t.Fatal("invalid delimiter")
	}
	var out bytes.Buffer
	w, err := NewWriter(&out, []string{"name"}, Options{Format: "csv", Protect: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"", "=1+2", "  @a", "\t-x"} {
		if err = w.Write([]*string{&value}); err != nil {
			t.Fatal(err)
		}
	}
	if err = w.Write(nil); err == nil {
		t.Fatal("accepted a changed schema")
	}
	if err := w.Finish(); err != nil || w.Protected != 3 || !strings.Contains(out.String(), "'=1+2") {
		t.Fatal(out.String(), err)
	}
	r, err := NewReader(&out, Options{Format: "csv"})
	if err != nil {
		t.Fatal(err)
	}
	first, err := r.Read()
	if err != nil || *first[0] != "" {
		t.Fatal("lost single empty value")
	}
}
