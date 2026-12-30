// Builds signed Covey packages (ID.coveypack in the current folder) and their signed list for a download server with the publisher key from COVEY_ADDON_SEED, and prints the public key builds must trust.
package main

import (
	"covey/internal/addonpack"
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		log.Fatal("covey-pack public | VERSION ID=FILE_OR_FOLDER ... (COVEY_ADDON_SEED: 64 hex digits)\ncovey-pack key FILE | repo REPO.json KEYFILE FOLDER (your own repository, docs/PLUGINS.md)")
	}
	if run := map[string]func([]string) error{"key": newKey, "repo": buildRepo}[os.Args[1]]; run != nil {
		if err := run(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	seed, err := hex.DecodeString(strings.TrimSpace(os.Getenv("COVEY_ADDON_SEED")))
	if err != nil || len(seed) != ed25519.SeedSize {
		log.Fatal("COVEY_ADDON_SEED must be 64 hex digits (scripts/addon_key.sh)")
	}
	key := ed25519.NewKeyFromSeed(seed)
	public := hex.EncodeToString(key.Public().(ed25519.PublicKey))
	if len(os.Args) > 2 {
		var wg sync.WaitGroup
		for _, arg := range os.Args[2:] {
			wg.Go(func() {
				if err := pack(arg, os.Args[1], key); err != nil {
					log.Fatal(arg, ": ", err)
				}
			})
		}
		wg.Wait()
		if err := list("Covey", "Covey's own add-ons, links and app", key, public); err != nil {
			log.Fatal(err)
		}
	}
	fmt.Println(public)
}

func pack(arg, version string, key ed25519.PrivateKey) error {
	id, path, ok := strings.Cut(arg, "=")
	if !ok {
		return fmt.Errorf("expected ID=FILE_OR_FOLDER")
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	var raw []byte
	if info.IsDir() {
		raw, err = addonpack.PackTree(path)
	} else {
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return err
	}
	data, err := addonpack.Sign(id, version, os.Getenv("COVEY_ADDON_MIN_CORE"), raw, key)
	if err != nil {
		return err
	}
	return os.WriteFile(id+addonpack.Extension, data, 0644)
}

// list signs the list of every package in the current folder, all checked with the same key.
func list(name, about string, key ed25519.PrivateKey, public string) error {
	files, err := filepath.Glob("*" + addonpack.Extension)
	if err != nil {
		return err
	}
	sort.Strings(files)
	var offers []addonpack.Offer
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		m, err := addonpack.ReadManifest(data, public)
		if err != nil || m.ID+addonpack.Extension != file {
			return fmt.Errorf("%s: not a package signed with this key", file)
		}
		offers = append(offers, addonpack.Offer{Manifest: m, Packed: int64(len(data))})
	}
	data, err := addonpack.SignCatalog(name, about, offers, key)
	if err != nil {
		return err
	}
	return os.WriteFile(addonpack.CatalogName, data, 0644)
}
