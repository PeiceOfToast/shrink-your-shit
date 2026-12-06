// Copyright (C) shrink-your-shit contributors. Licensed under AGPL-3.0-or-later.

package remote

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A transfer the server answers worker_removed is a removal, not a trouble to retry: the transfer gives up at once.

const removedBody = `{"error":{"code":"worker_removed","message":"This worker was removed by the server."}}`

func TestATransferRefusedAsRemovedIsARemoval(t *testing.T) {
	res := &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader(removedBody))}
	err := transferRefusal(res)
	if !errors.Is(err, ErrWorkerRemoved) {
		t.Fatalf("a transfer refused as removed = %v; want ErrWorkerRemoved", err)
	}
	if err.Error() != "This worker was removed by the server." {
		t.Errorf("the message = %q; want the server's sentence", err.Error())
	}
}

func TestADownloadRemovedWorkerIsNotRetried(t *testing.T) {
	shortTransfer(t)
	var gets int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gets++
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(removedBody))
	}))
	defer srv.Close()

	c := &Client{Address: srv.URL, WorkDir: t.TempDir()}
	c.token = "test-token"
	err := c.download(context.Background(), aNoMountJob(), filepath.Join(t.TempDir(), "original.bin"))
	if !errors.Is(err, ErrWorkerRemoved) {
		t.Fatalf("the download = %v; want ErrWorkerRemoved", err)
	}
	if gets != 1 {
		t.Fatalf("the download asked %d times; a removed worker asks once", gets)
	}
}

func TestAnUploadRemovedWorkerIsNotRetried(t *testing.T) {
	shortTransfer(t)
	var puts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			w.Header().Set("Upload-Offset", "0")
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			puts++
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(removedBody))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	file := filepath.Join(t.TempDir(), "part.bin")
	if err := os.WriteFile(file, []byte("uploaded"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Client{Address: srv.URL, WorkDir: t.TempDir()}
	c.token = "test-token"
	err := c.uploadPart(context.Background(), aNoMountJob(), file, "video", 0)
	if !errors.Is(err, ErrWorkerRemoved) {
		t.Fatalf("the upload = %v; want ErrWorkerRemoved", err)
	}
	if puts != 1 {
		t.Fatalf("the upload was sent %d times; a removed worker sends it once", puts)
	}
}
