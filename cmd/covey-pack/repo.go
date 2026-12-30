// Makes a repository of plugins for anyone: `key FILE` creates its private key, `repo REPO.json KEYFILE FOLDER` signs the plugins the description names and writes a folder to put on any web server.
package main

import (
	"covey/internal/addonpack"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// repoDescription is REPO.json.
type repoDescription struct {
	Name    string `json:"name"`
	About   string `json:"about"`
	Plugins []struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		MinCore string `json:"min_core"`
		addonpack.Plugin
		// Files are the programs by target (linux-x86_64, linux-aarch64, android-aarch64,
		// android-x86_64), relative to REPO.json.
		Files map[string]string `json:"files"`
	} `json:"plugins"`
}

func newKey(args []string) error {
	if len(args) != 1 {
		return errors.New("covey-pack key FILE")
	}
	seed := make([]byte, ed25519.SeedSize)
	_, _ = rand.Read(seed)
	f, err := os.OpenFile(args[0], os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintln(f, hex.EncodeToString(seed)); err == nil {
		err = f.Close()
	}
	if err == nil {
		fmt.Println(hex.EncodeToString(ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)))
	}
	return err
}

func buildRepo(args []string) error {
	if len(args) != 3 {
		return errors.New("covey-pack repo REPO.json KEYFILE FOLDER")
	}
	raw, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	var d repoDescription
	if err = json.Unmarshal(raw, &d); err != nil {
		return fmt.Errorf("%s: %w", args[0], err)
	}
	raw, err = os.ReadFile(args[1])
	if err != nil {
		return err
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("the key file must hold 64 hex digits (covey-pack key FILE)")
	}
	key := ed25519.NewKeyFromSeed(seed)
	base, err := filepath.Abs(filepath.Dir(args[0]))
	if err != nil {
		return err
	}
	if err = os.MkdirAll(args[2], 0755); err != nil {
		return err
	}
	if err = os.Chdir(args[2]); err != nil {
		return err
	}
	for _, p := range d.Plugins {
		if !addonpack.IsPlugin(p.ID) {
			return fmt.Errorf("%q cannot be a plugin's id: use 2 to 31 small letters, digits and _ that Covey does not use itself", p.ID)
		}
		for target, file := range p.Files {
			if !filepath.IsAbs(file) {
				file = filepath.Join(base, file)
			}
			program, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			id := target + "-" + p.ID
			data, err := addonpack.SignPlugin(id, p.Version, p.MinCore, p.Plugin, program, key)
			if err != nil {
				return fmt.Errorf("%s: %w", id, err)
			}
			if err = os.WriteFile(id+addonpack.Extension, data, 0644); err != nil {
				return err
			}
		}
	}
	public := hex.EncodeToString(key.Public().(ed25519.PublicKey))
	if err = list(d.Name, d.About, key, public); err != nil {
		return err
	}
	fmt.Println(public)
	return nil
}
