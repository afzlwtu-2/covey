package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"devicebridge/internal/vault"
)

func TestMediaServerStreamsVaultRangesDuringRepeatedUnlocks(t *testing.T) {
	state := t.TempDir()
	dir := filepath.Join(t.TempDir(), "v")
	if err := vault.Create(dir, "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	record, err := registerVault(state, "v", dir)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := vault.Unlock(dir, "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	v, _ := vault.Open(dir, keys)
	data := make([]byte, 200_000)
	rand.Read(data)
	if _, err := v.WriteFile("/big.bin", bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	v.Close()
	key := base64.StdEncoding.EncodeToString(keys.Raw())
	ms := &mediaServer{state: state, token: "tok", vaults: map[string]*vault.Vault{}}
	srv := httptest.NewServer(ms)
	defer srv.Close()
	target := srv.URL + "/tok/vault/" + record.ID + "?path=" + url.QueryEscape("/big.bin")
	if resp, _ := http.Get(target); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("locked vault served: %d", resp.StatusCode)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 40)
	for i := range 20 {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := ms.control(mediaCommand{Op: "unlock", ID: record.ID, Key: key}); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if err := ms.control(mediaCommand{Op: "unlock", ID: record.ID, Key: key}); err != nil {
				errs <- err
				return
			}
			start := i * 7000
			req, _ := http.NewRequest(http.MethodGet, target, nil)
			req.Header.Set("Range", "bytes="+strconv.Itoa(start)+"-"+strconv.Itoa(start+4999))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				errs <- err
				return
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusPartialContent || !bytes.Equal(body, data[start:start+5000]) {
				errs <- io.ErrUnexpectedEOF
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if resp, _ := http.Get(srv.URL + "/wrong/vault/" + record.ID + "?path=/big.bin"); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("wrong token: %d", resp.StatusCode)
	}
	ms.control(mediaCommand{Op: "lock", ID: record.ID})
	if resp, _ := http.Get(target); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("served after lock: %d", resp.StatusCode)
	}
}
