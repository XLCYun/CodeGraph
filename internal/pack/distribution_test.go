package pack

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// Exercise the real release archives via the same installer used for
// GitHub downloads. The fixture supplies only the HTTP response body.
func TestDistribution(t *testing.T) {
	manifest := os.Getenv("CODEGRAPH_PACK_REGISTRY")
	if manifest == "" {
		t.Skip("requires a built host registry")
	}
	data, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := ParseRegistry(data, platform)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range registry.Packs {
		t.Run(spec.ID, func(t *testing.T) {
			bin, cache := t.TempDir(), t.TempDir()
			requests := 0
			client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				requests++
				if filepath.Base(r.URL.Path) != spec.Asset() {
					t.Fatal(r.URL.Path)
				}
				archive, err := os.Open(filepath.Join(filepath.Dir(manifest), spec.Asset()))
				if err != nil {
					return nil, err
				}
				return &http.Response{StatusCode: 200, Body: archive}, nil
			})}
			entry, err := spec.Resolve(context.Background(), bin, cache, false, client)
			if err != nil {
				t.Fatal(err)
			}
			if next, err := spec.Resolve(context.Background(), bin, cache, true, client); err != nil || next != entry || requests != 1 {
				t.Fatalf("offline resolution: %v, got %q after %d requests", err, next, requests)
			}
			for name := range spec.Resources {
				if err := os.Remove(filepath.Join(filepath.Dir(entry), name)); err != nil {
					t.Fatal(err)
				}
				if _, err := spec.Resolve(context.Background(), bin, cache, true, client); err != ErrIntegrity {
					t.Fatal("incomplete bundle", err)
				}
				break
			}
		})
	}
}
