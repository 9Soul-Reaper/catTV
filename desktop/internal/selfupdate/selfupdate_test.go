package selfupdate

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func waitPhase(t *testing.T, m *Manager, want string, timeout time.Duration) State {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		st := m.State()
		if st.Phase == want {
			return st
		}
		if st.Phase == "error" && want != "error" {
			t.Fatalf("unexpected error phase: %s", st.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timeout waiting for %q, last phase=%q err=%q", want, st.Phase, st.Error)
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func TestDownloadVerifyReady(t *testing.T) {
	t.Setenv("CATTV_ALLOW_INSECURE_UPDATE", "1")
	payload := make([]byte, 512*1024)
	for i := range payload {
		payload[i] = byte(i * 7)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/catTV-9.9.9-windows-x64.exe" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Length", "524288")
		w.Write(payload)
	}))
	defer srv.Close()

	m := New(t.TempDir())
	err := m.Start(Asset{
		Version: "v9.9.9",
		Name:    "catTV-9.9.9-windows-x64.exe",
		URL:     srv.URL + "/catTV-9.9.9-windows-x64.exe",
		Size:    int64(len(payload)),
		Digest:  sha256Hex(payload),
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	// Must first pass through verifying, then settle at ready.
	st := waitPhase(t, m, "ready", 5*time.Second)
	if st.Received != int64(len(payload)) || st.Total != int64(len(payload)) {
		t.Fatalf("unexpected sizes: received=%d total=%d", st.Received, st.Total)
	}
	if st.Percent != 100 {
		t.Fatalf("percent = %v, want 100", st.Percent)
	}
	file, err := m.readyFile()
	if err != nil {
		t.Fatalf("readyFile: %v", err)
	}
	got, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("read staged file: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("staged file content differs from payload")
	}
	if _, err := os.Stat(file + ".part"); !os.IsNotExist(err) {
		t.Fatalf(".part file should be renamed away after verification")
	}
	if m.State().Phase != "ready" {
		t.Fatalf("state must stay ready, got %s", m.State().Phase)
	}
}

func TestDigestMismatchRejected(t *testing.T) {
	t.Setenv("CATTV_ALLOW_INSECURE_UPDATE", "1")
	payload := []byte("this is not the release you are looking for")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(payload)
	}))
	defer srv.Close()

	m := New(t.TempDir())
	if err := m.Start(Asset{
		Version: "9.9.9",
		Name:    "catTV-9.9.9-linux-amd64.tar.gz",
		URL:     srv.URL + "/pkg.tar.gz",
		Size:    int64(len(payload)),
		Digest:  "sha256:0000000000000000000000000000000000000000000000000000000000000000",
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st := waitPhase(t, m, "error", 5*time.Second)
	if st.Error == "" {
		t.Fatal("error message should explain the checksum failure")
	}
	if _, err := m.readyFile(); err == nil {
		t.Fatal("readyFile must fail after checksum mismatch")
	}
}

func TestHTTPFailure(t *testing.T) {
	t.Setenv("CATTV_ALLOW_INSECURE_UPDATE", "1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()

	m := New(t.TempDir())
	if err := m.Start(Asset{Version: "9.9.9", Name: "pkg.exe", URL: srv.URL + "/pkg.exe"}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st := waitPhase(t, m, "error", 5*time.Second)
	if st.Error == "" {
		t.Fatal("error message should be set for HTTP 404")
	}
}

func TestCancelStopsDownload(t *testing.T) {
	t.Setenv("CATTV_ALLOW_INSECURE_UPDATE", "1")
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1048576")
		fl, _ := w.(http.Flusher)
		for i := 0; i < 64; i++ {
			select {
			case <-release:
				return
			case <-r.Context().Done():
				return
			case <-time.After(20 * time.Millisecond):
			}
			w.Write(make([]byte, 8192))
			if fl != nil {
				fl.Flush()
			}
		}
	}))
	defer func() { close(release); srv.Close() }()

	m := New(t.TempDir())
	if err := m.Start(Asset{Version: "9.9.9", Name: "slow.exe", URL: srv.URL + "/slow.exe", Size: 1048576}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	time.Sleep(80 * time.Millisecond)
	m.Cancel()
	if st := m.State(); st.Phase != "idle" {
		t.Fatalf("after cancel phase = %q, want idle", st.Phase)
	}
	// The partial file must not linger as a ready download.
	time.Sleep(150 * time.Millisecond)
	if st := m.State(); st.Phase != "idle" {
		t.Fatalf("download should stay cancelled, got phase=%q err=%q", st.Phase, st.Error)
	}
	if _, err := m.readyFile(); err == nil {
		t.Fatal("cancelled download must not be installable")
	}
}

func TestNormalizeDigest(t *testing.T) {
	h := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	if got := normalizeDigest("SHA256:" + h); got != h {
		t.Fatalf("normalizeDigest failed: %q", got)
	}
	if got := normalizeDigest("sha256:zz"); got != "" {
		t.Fatalf("invalid digest should be empty, got %q", got)
	}
	if got := normalizeDigest(""); got != "" {
		t.Fatalf("empty digest should be empty, got %q", got)
	}
}

func TestStartRejectsBadInput(t *testing.T) {
	m := New(t.TempDir())
	if err := m.Start(Asset{Version: "1", Name: "a.exe", URL: ""}); err == nil {
		t.Fatal("empty URL should be rejected")
	}
	if err := m.Start(Asset{Version: "1", Name: "a.exe", URL: "file:///etc/passwd"}); err == nil {
		t.Fatal("non-http URL should be rejected")
	}
	if st := m.State(); st.Phase != "idle" {
		t.Fatalf("rejected starts must not change state, got %q", st.Phase)
	}
}
