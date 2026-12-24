package dbworker

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	p "build-studio/pkg/agentprotocol"
)

func TestRejectInvalidFrames(t *testing.T) {
	for _, req := range []p.DBRequest{
		{SQL: strings.Repeat("a", maxFrame)},
		{SQL: string([]byte{0xff})},
		{Params: make([]*string, maxColumns+1)},
		{Batch: make([][]*string, p.DatabasePageLimit+1)},
		{ParamTypes: make([]string, maxColumns+1)},
	} {
		if _, err := encodeCall(1, req); !errors.Is(err, errFrame) {
			t.Fatal("accepted oversized or malformed input")
		}
	}
	for _, size := range []uint32{0, 1, 4, maxFrame + 1, ^uint32(0)} {
		data := binary.BigEndian.AppendUint32(nil, size)
		data = binary.BigEndian.AppendUint32(data, 1)
		if err := readReply(bytes.NewReader(data), 1, "h2", &p.DBResponse{}); err == nil {
			t.Errorf("accepted malformed reply of %d bytes", size)
		}
	}
}

func TestResponseJSONSizeBudget(t *testing.T) {
	// Control bytes and HTML characters can expand sixfold on the JSON wire.
	text := strings.Repeat("<", p.DatabasePayloadLimit/6)
	res := p.DBResponse{Columns: []p.DBColumn{{Name: "x"}}, Rows: [][]*string{{&text}}}
	if fitsResponse(&res, len(text)+100) {
		t.Fatal("oversized escaped result accepted")
	}
	text = strings.Repeat("a", len(text))
	if !fitsResponse(&res, len(text)+100) {
		t.Fatal("valid large result rejected")
	}
	res.Metadata = &p.DBMetadata{Kinds: []string{strings.Repeat("<", p.DatabasePayloadLimit/6)}}
	if fitsResponse(&res, 100) {
		t.Fatal("metadata skipped exact JSON sizing")
	}
}

func TestNoExternalInputAsClasspath(t *testing.T) {
	for _, path := range []string{"*", "a\nb.jar", "x\ry.jar"} {
		if !invalidClasspath(path) {
			t.Errorf("invalid classpath accepted %q", path)
		}
	}
	cfg := Config{CacheDir: t.TempDir(), URL: "jdbc:dummy", Class: "Driver", Engine: "test", Jars: []string{"relative.jar"}}
	if _, _, err := Open(t.Context(), cfg); err == nil {
		t.Fatal("accepted relative jar path")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := Open(ctx, cfg); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled open was attempted")
	}
}

func FuzzReply(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0, 0, 0, 4, 0, 0, 0, 1})
	f.Fuzz(func(t *testing.T, frame []byte) {
		if len(frame) > 65536 {
			return
		}
		data := binary.BigEndian.AppendUint32(nil, uint32(4+len(frame)))
		data = binary.BigEndian.AppendUint32(data, 1)
		data = append(data, frame...)
		_ = readReply(bytes.NewReader(data), 1, "h2", &p.DBResponse{})
	})
}
