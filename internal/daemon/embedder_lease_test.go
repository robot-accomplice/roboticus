// Code organization: part of package daemon, split by responsibility to honor the ~500-line cap.
package daemon

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/llm"
)

// isolatedEmbedderConfig names a temp instance dir explicitly. An unnamed one falls back to the
// operator's real ~/.roboticus, and these tests write a fake llama-server into it.
func isolatedEmbedderConfig(t *testing.T) *core.Config {
	t.Helper()
	home := t.TempDir()
	cfg := core.DefaultConfig()
	cfg.Database.Path = filepath.Join(home, "state.db")
	cfg.Memory.EmbeddingEngine = "bundled"
	if dir, explicit := core.InstanceDirExplicit(&cfg); !explicit || dir != home {
		t.Fatalf("SAFETY: the instance dir resolved to %q (explicit=%v), not the temp dir", dir, explicit)
	}
	return &cfg
}

// unusedPort points ROBOTICUS_EMBEDDER_PORT at a port nothing listens on, so a live sidecar on the
// default port (a running daemon's) cannot be picked up by a test that means to start one.
func unusedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	t.Setenv(llm.EnvEmbedderPort, strconv.Itoa(port))
	return port
}

// fakeSidecar serves /health and OpenAI-style /v1/embeddings. With valid=true the vectors are
// 768-dimensional and semantically ordered (the second input is nearer the first than the third),
// which is what ValidateSidecarEmbeddings demands of the real nomic model.
func fakeSidecar(t *testing.T, valid bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
		case "/v1/embeddings":
			var req struct {
				Input []string `json:"input"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			type item struct {
				Index     int       `json:"index"`
				Embedding []float64 `json:"embedding"`
			}
			out := struct {
				Data []item `json:"data"`
			}{}
			for i := range req.Input {
				v := make([]float64, 768)
				if valid {
					switch i {
					case 0:
						v[0] = 1
					case 1:
						v[0], v[1] = 1, 0.1
					default:
						v[1] = 1
					}
				}
				out.Data = append(out.Data, item{Index: i, Embedding: v})
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	port := srv.Listener.Addr().(*net.TCPAddr).Port
	t.Setenv(llm.EnvEmbedderPort, strconv.Itoa(port))
	return srv
}

// A live embedder is used as it is. Both release gates need ONE validated bundled sidecar; a running
// daemon already has one, and starting a second on the same port is what made the local gate phase
// impossible to pass with a daemon up. Releasing a borrowed sidecar must leave it running.
func TestEnsureBundledEmbedder_UsesALiveEmbedder(t *testing.T) {
	srv := fakeSidecar(t, true)
	lease, err := EnsureBundledEmbedder(context.Background(), isolatedEmbedderConfig(t))
	if err != nil {
		t.Fatalf("a live, valid embedder must be used: %v", err)
	}
	if !lease.Reused {
		t.Fatal("the live embedder was not reused")
	}
	lease.Release()
	resp, err := http.Get(srv.URL + "/health")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("releasing a borrowed embedder must leave it running: %v", err)
	}
	_ = resp.Body.Close()
}

// A port that answers but does not embed like the pinned model is not an embedder to borrow, and
// it is not ours to stop. The lease fails loudly and the process keeps running.
func TestEnsureBundledEmbedder_RefusesAnInvalidOccupant(t *testing.T) {
	srv := fakeSidecar(t, false)
	_, err := EnsureBundledEmbedder(context.Background(), isolatedEmbedderConfig(t))
	if err == nil || !strings.Contains(err.Error(), "not a valid") {
		t.Fatalf("an occupant that fails validation must be refused, got %v", err)
	}
	resp, getErr := http.Get(srv.URL + "/health")
	if getErr != nil || resp.StatusCode != http.StatusOK {
		t.Fatal("the lease touched a process it does not own")
	}
	_ = resp.Body.Close()
}

// With nothing live, the provisioned embedder is started. On a host that is not provisioned that
// fails loudly, naming what is missing, and it never downloads the model: a gate that provisions
// what it checks passes on a host that was not ready.
func TestEnsureBundledEmbedder_RefusesAnUnprovisionedHost(t *testing.T) {
	unusedPort(t)
	cfg := isolatedEmbedderConfig(t)

	_, err := EnsureBundledEmbedder(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "llama-server") {
		t.Fatalf("a host without the embedder runtime must fail naming llama-server, got %v", err)
	}

	bin := llm.SidecarBinaryPath(cfg)
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err = EnsureBundledEmbedder(context.Background(), cfg)
	if err == nil || !strings.Contains(err.Error(), "model") {
		t.Fatalf("a host without the embedding model must fail naming the model, got %v", err)
	}
	if _, statErr := os.Stat(llm.BundledGGUFPath(cfg, llm.BundledNomicGGUF)); statErr == nil {
		t.Fatal("the lease downloaded the model; a gate must not provision what it checks")
	}
}
