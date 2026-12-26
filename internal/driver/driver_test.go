package driver_test

import (
	"os"
	"path/filepath"
	"testing"

	"barelyworkingcode/operator/internal/chiefpin"
	"barelyworkingcode/operator/internal/driver"
)

func TestDriverStoreAndCache(t *testing.T) {
	dir := t.TempDir()
	write := func(path string, body []byte) {
		t.Helper()
		if err := os.WriteFile(path, body, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	storeDir := filepath.Join(dir, "drivers")
	if err := os.Mkdir(storeDir, 0o700); err != nil {
		t.Fatal(err)
	}
	first := chiefpin.Driver{Name: "fake", Body: []byte("#!/bin/sh\n"), SHA256: "a8076d3d28d21e02012b20eaf7dbf75409a6277134439025f282e368e3305abf"}
	next := chiefpin.Driver{Name: "fake", Body: []byte("#!/bin/sh\nexit 0\n"), SHA256: "306c6ca7407560340797866e077e053627ad409277d1b9da58106fce4cf717cb"}
	write(filepath.Join(storeDir, "fake"), first.Body)
	if err := os.Symlink("fake", filepath.Join(storeDir, "link")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(storeDir, "oversize"), make([]byte, 256*1024+1))
	store := driver.Open(dir)
	if body, sha, err := store.Read("fake"); err != nil || sha != first.SHA256 || string(body) != string(first.Body) {
		t.Fatalf("read fake: body %q, hash %q, error %v", body, sha, err)
	}
	for _, name := range []string{"link", "oversize"} {
		if _, _, err := store.Read(name); err == nil {
			t.Errorf("store read accepted %s", name)
		}
	}
	cache := filepath.Join(dir, "cache", "drivers")
	for _, version := range []chiefpin.Driver{first, next} {
		if err := driver.Materialize(dir, []chiefpin.Driver{version}); err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(cache, "fake-"+version.SHA256[:16])
		if got, err := driver.ResolveCached(dir, "fake", version.SHA256); err != nil || got != want {
			t.Fatalf("resolve cached version: got %q, %v, want %q", got, err, want)
		}
	}
	path := filepath.Join(cache, "fake-306c6ca740756034")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("cache entry should be executable and private: %v, %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(cache, "fake-a8076d3d28d21e02")); !os.IsNotExist(err) {
		t.Fatalf("old cached version still present: %v", err)
	}
	write(path, first.Body)
	if _, err := driver.ResolveCached(dir, "fake", next.SHA256); err == nil {
		t.Fatal("resolve accepted a cached driver whose SHA-256 changed")
	}
}
