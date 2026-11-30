package agentruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strconv"
	"time"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func (r *Runtime) transferRequest(ctx context.Context, method, path, token string, data []byte, headers map[string]string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, r.httpURL+p.TransfersPath+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := r.http.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return nil, fmt.Errorf("transfer %s failed (HTTP %d)", method, response.StatusCode)
	}
	return response, nil
}

func transferRetry(ctx context.Context, action func(context.Context) error) error {
	var err error
	for attempt := range 4 {
		request, cancel := context.WithTimeout(ctx, 90*time.Second)
		err = action(request)
		cancel()
		if err == nil {
			return nil
		}
		if attempt == 3 {
			break
		}
		timer := time.NewTimer(time.Duration(1<<attempt) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}

func validTransfer(t p.Transfer, direction string) bool {
	return p.ValidID(t.ID) && p.ValidID(t.Token) && p.ValidSHA(t.SHA256) && t.Direction == direction &&
		t.Size >= 0 && t.Size <= agentwire.FileLimit && t.ChunkSize == agentwire.ChunkSize
}

func (r *Runtime) download(ctx context.Context, t p.Transfer, file string) error {
	if !validTransfer(t, "download") {
		return fmt.Errorf("invalid download manifest")
	}
	if size, digest, err := agentwire.Digest(ctx, file); err == nil && size == t.Size && digest == t.SHA256 {
		return nil
	}
	part := file + ".part"
	f, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	offset := min(info.Size(), t.Size)
	if offset != t.Size {
		offset -= offset % t.ChunkSize
	}
	if err := f.Truncate(offset); err != nil {
		return err
	}
	for offset < t.Size {
		chunk := min(t.ChunkSize, t.Size-offset)
		err := transferRetry(ctx, func(request context.Context) error {
			response, err := r.transferRequest(request, http.MethodGet, "/"+t.ID+"/content", t.Token, nil, map[string]string{
				"Range": fmt.Sprintf("bytes=%d-%d", offset, offset+chunk-1), "X-Chunk-Offset": strconv.FormatInt(offset, 10),
			})
			if err != nil {
				return err
			}
			defer response.Body.Close()
			data, err := io.ReadAll(io.LimitReader(response.Body, chunk+1))
			if err != nil || response.StatusCode != http.StatusPartialContent || int64(len(data)) != chunk ||
				response.Header.Get("X-Chunk-SHA256") != fmt.Sprintf("%x", sha256.Sum256(data)) {
				return fmt.Errorf("download chunk integrity check failed")
			}
			_, err = f.WriteAt(data, offset)
			return err
		})
		if err != nil {
			return err
		}
		offset += chunk
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	size, digest, err := agentwire.Digest(ctx, part)
	if err != nil || size != t.Size || digest != t.SHA256 {
		_ = os.Remove(part)
		return fmt.Errorf("download integrity check failed")
	}
	return os.Rename(part, file)
}

func (r *Runtime) upload(ctx context.Context, req p.UploadRequest, file *os.File) (p.Artifact, error) {
	result := p.Artifact{Name: req.FileName, Size: req.Size, SHA256: req.SHA256, Path: req.Path, StepID: req.StepID}
	data, err := json.Marshal(req)
	if err != nil {
		return result, err
	}
	var t p.Transfer
	err = transferRetry(ctx, func(request context.Context) error {
		response, err := r.transferRequest(request, http.MethodPost, "", "", data, map[string]string{"Content-Type": "application/json"})
		if err != nil {
			return err
		}
		defer response.Body.Close()
		return json.NewDecoder(io.LimitReader(response.Body, 32<<10)).Decode(&t)
	})
	if err != nil {
		return result, err
	}
	if !validTransfer(t, "upload") || t.SHA256 != req.SHA256 || t.Size != req.Size {
		return result, fmt.Errorf("invalid upload manifest")
	}
	result.TransferID = t.ID
	base := "/" + t.ID
	defer func() {
		if ctx.Err() != nil {
			cancelCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
			defer stop()
			if response, err := r.transferRequest(cancelCtx, http.MethodDelete, base, t.Token, nil, nil); err == nil {
				response.Body.Close()
			}
		}
	}()
	var state p.TransferStatus
	err = transferRetry(ctx, func(request context.Context) error {
		response, err := r.transferRequest(request, http.MethodGet, base, t.Token, nil, nil)
		if err != nil {
			return err
		}
		defer response.Body.Close()
		return json.NewDecoder(io.LimitReader(response.Body, 128<<10)).Decode(&state)
	})
	if err != nil || state.Complete {
		return result, err
	}
	for offset := int64(0); offset < t.Size; offset += t.ChunkSize {
		index := int(offset / t.ChunkSize)
		if slices.Contains(state.Received, index) {
			continue
		}
		buf := make([]byte, min(t.ChunkSize, t.Size-offset))
		if _, err := file.ReadAt(buf, offset); err != nil {
			return result, err
		}
		err := transferRetry(ctx, func(request context.Context) error {
			response, err := r.transferRequest(request, http.MethodPut, base+"/chunks/"+strconv.Itoa(index), t.Token, buf,
				map[string]string{"X-Chunk-SHA256": fmt.Sprintf("%x", sha256.Sum256(buf))})
			if err != nil {
				return err
			}
			return response.Body.Close()
		})
		if err != nil {
			return result, err
		}
	}
	err = transferRetry(ctx, func(request context.Context) error {
		response, err := r.transferRequest(request, http.MethodPost, base+"/complete", t.Token, nil, nil)
		if err != nil {
			return err
		}
		return response.Body.Close()
	})
	return result, err
}
