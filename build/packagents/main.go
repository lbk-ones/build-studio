// Command packagents compresses the two offline deployment payloads on the build host.
package main

import (
	"bytes"
	"log"
	"os"
	"path/filepath"

	"github.com/klauspost/compress/zstd"
)

func main() {
	writer, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedBestCompression), zstd.WithEncoderConcurrency(1))
	if err != nil {
		log.Fatal(err)
	}
	defer writer.Close()
	reader, err := zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
	if err != nil {
		log.Fatal(err)
	}
	defer reader.Close()
	for _, arch := range []string{"amd64", "arm64"} {
		name := "buildstudio-agent-linux-" + arch
		data, err := os.ReadFile(filepath.Join("bin", "bundle", name))
		if err != nil {
			log.Fatal(err)
		}
		packed := writer.EncodeAll(data, nil)
		check, err := reader.DecodeAll(packed, nil)
		if err != nil || len(data) == 0 || !bytes.Equal(data, check) {
			log.Fatalf("%s: failed compression round-trip: %v", name, err)
		}
		if err := os.WriteFile(filepath.Join("internal", "desktop", "agentbin", name+".zst"), packed, 0644); err != nil {
			log.Fatal(err)
		}
		log.Printf("%s: %d -> %d bytes", name, len(data), len(packed))
	}
}
