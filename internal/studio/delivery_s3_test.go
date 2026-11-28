package studio

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestS3DeliveryFromPipeline(t *testing.T) {
	const accessKey, secretKey, sessionToken = "test-access-key", "test-s3-secret", "test-s3-session"
	const smallPath = "/build-releases/releases/v1/dist/nested/release notes.txt"
	const largePath = "/build-releases/releases/v1/dist/payload.bin"
	const largeSize = 17 * 1024 * 1024
	type uploadedPart struct {
		number string
		size   int64
	}
	parts := make(chan uploadedPart, 6)
	smallObject := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth := r.Header.Get("Authorization"); !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential="+accessKey+"/") ||
			!strings.Contains(auth, "/us-test-1/s3/aws4_request") || r.Header.Get("X-Amz-Security-Token") != sessionToken {
			http.Error(w, "invalid credentials", http.StatusForbidden)
			return
		}
		query := r.URL.Query()
		switch {
		case r.Method == http.MethodPut && r.URL.Path == smallPath:
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
			}
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "text/plain") {
				t.Error("expected the uploaded text file to be marked as text/plain")
			}
			smallObject <- string(data)
			w.Header().Set("ETag", `"small-object"`)
		case r.Method == http.MethodPost && r.URL.Path == largePath && query.Has("uploads"):
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprint(w, "<InitiateMultipartUploadResult><UploadId>test-upload</UploadId></InitiateMultipartUploadResult>")
		case r.Method == http.MethodPut && r.URL.Path == largePath && query.Get("uploadId") == "test-upload":
			size, err := io.Copy(io.Discard, r.Body)
			if err != nil {
				t.Error(err)
			}
			parts <- uploadedPart{
				number: query.Get("partNumber"),
				size:   size,
			}
			w.Header().Set("ETag", `"test-part"`)
		case r.Method == http.MethodPost && r.URL.Path == largePath && query.Get("uploadId") == "test-upload":
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprint(w, "<CompleteMultipartUploadResult><ETag>test-large-object</ETag></CompleteMultipartUploadResult>")
		default:
			t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	credential, err := s.SaveCredential(CredentialRequest{
		Credential: Credential{
			Name:     "Test S3",
			Kind:     "s3",
			Host:     server.URL + "/",
			Username: accessKey,
		},
		Secret:       secretKey,
		SessionToken: sessionToken,
	})
	if err != nil || credential.Host != server.URL {
		t.Fatalf("saving S3 credential: %v", err)
	}
	stored, secret, err := s.credentialSecret(credential.ID, credential.Revision)
	if err != nil || stored != credential || secret.Secret != secretKey || secret.SessionToken != sessionToken {
		t.Fatalf("reading S3 credential from the vault: %v", err)
	}
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "dist", "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "dist", "nested", "release notes.txt"), []byte("release payload"), 0600); err != nil {
		t.Fatal(err)
	}
	largeFile := filepath.Join(work, "dist", "payload.bin")
	if err := os.WriteFile(largeFile, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(largeFile, largeSize); err != nil {
		t.Fatal(err)
	}
	project, err := s.Import(t.Context(), ImportRequest{
		Source: "local",
		Value:  work,
		Name:   "S3 project",
	})
	if err != nil {
		t.Fatal(err)
	}
	pipeline, err := s.SavePipeline(Pipeline{
		Name: "S3 pipeline",
		Stages: []Stage{{
			Name: "Publish",
			Steps: []Step{
				{
					Name:         "S3 upload",
					Component:    s3UploadComponent,
					CredentialID: credential.ID,
					Settings: map[string]string{
						"source": "dist/**/*", "bucket": "build-releases", "region": "us-test-1", "prefix": "releases/${params.version}/",
					},
				},
			},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	request := RunRequest{
		ProjectID:  project.ID,
		PipelineID: pipeline.ID,
		Params:     map[string]string{"version": "v1"},
	}
	plan, err := s.Preview(t.Context(), request)
	if err != nil || len(plan.Problems) != 0 {
		t.Fatalf("preview: %v, %v", plan.Problems, err)
	}
	preview, err := json.Marshal(plan)
	if err != nil || strings.Contains(string(preview), secretKey) || strings.Contains(string(preview), sessionToken) ||
		!strings.Contains(plan.Steps[0].Detail, "s3://build-releases/releases/v1/") {
		t.Fatalf("unexpected S3 preview: %v", err)
	}
	request.Approval = plan.Approval
	run, err := s.Start(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	waitForSuccess(t, s, run.ID)
	if len(smallObject) != 1 || <-smallObject != "release payload" {
		t.Fatal("the single-part object did not contain the expected file")
	}
	var total int64
	partNumbers := make(map[string]bool)
	for len(parts) > 0 {
		part := <-parts
		total += part.size
		partNumbers[part.number] = true
	}
	if len(partNumbers) < 2 || total != largeSize {
		t.Fatalf("multipart upload: got %d unique parts totaling %d bytes", len(partNumbers), total)
	}
	log, err := s.ReadLog(run.ID, 0)
	if err != nil || !strings.Contains(log.Text, "s3:/"+smallPath) || strings.Contains(log.Text, secretKey) || strings.Contains(log.Text, sessionToken) {
		t.Fatalf("unexpected S3 upload log: %v", err)
	}
}
