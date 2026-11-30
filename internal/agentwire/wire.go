package agentwire

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	p "build-studio/pkg/agentprotocol"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

func Send(ctx context.Context, conn *websocket.Conn, kind, correlation string, payload any) error {
	msg, err := p.Message(kind, correlation, payload)
	if err != nil {
		return err
	}
	return Write(ctx, conn, msg)
}

func Write(ctx context.Context, conn *websocket.Conn, msg p.Envelope) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return wsjson.Write(ctx, conn, msg)
}

func Read(ctx context.Context, conn *websocket.Conn) (p.Envelope, error) {
	var msg p.Envelope
	if err := wsjson.Read(ctx, conn, &msg); err != nil {
		return msg, err
	}
	return msg, msg.Validate()
}

func WriteJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return AtomicWrite(path, data)
}

func AtomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func ReadJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("read %s: %w", filepath.Base(path), err)
	}
	return nil
}
