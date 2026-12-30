//go:build !slim || public

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"covey/internal/publicshare"

	"golang.org/x/sys/unix"
)

type publicShareView struct {
	publicshare.Share
	Active     bool     `json:"active"`
	HTTPURLs   []string `json:"http_urls"`
	FTPURLs    []string `json:"ftp_urls"`
	Downloads  int64    `json:"downloads"`
	LastAccess int64    `json:"last_access,omitempty"`
	Missing    bool     `json:"missing,omitempty"`
}

// publicShareCommand manages owner-selected HTTP/FTP shares for unpaired devices.
func publicShareCommand(state string, args []string) error {
	if len(args) != 2 {
		return errors.New("public-share list|create|update|remove|settings|serve")
	}
	if args[1] == "serve" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		// The desktop app starts this on demand; it exits once nothing is
		// shared or when the agent already serves.
		publicshare.ServeUntilIdle(ctx, state)
		return nil
	}
	if args[1] == "list" {
		config, _, err := publicshare.Load(state)
		if err != nil {
			return err
		}
		if changed, _ := publicshare.AssignCodes(config); changed {
			// Shares made before short links get a code once.
			if err := editPublicShares(state, func(c *publicshare.Config) error {
				_, err := publicshare.AssignCodes(c)
				return err
			}); err != nil {
				return err
			}
			if config, _, err = publicshare.Load(state); err != nil {
				return err
			}
		}
		return output(publicShareListing(state, config))
	}
	var request struct {
		ID               string  `json:"id"`
		Path             string  `json:"path"`
		Name             *string `json:"name"`
		Alias            string  `json:"alias"`
		Key              string  `json:"key"`
		Password         *string `json:"password"`
		GeneratePassword bool    `json:"generate_password"`
		HTTP             *bool   `json:"http"`
		FTP              *bool   `json:"ftp"`
		Disabled         *bool   `json:"disabled"`
		ExpiresInHours   *int    `json:"expires_in_hours"`
		HTTPPort         *int    `json:"http_port"`
		FTPPort          *int    `json:"ftp_port"`
		AllowPublic      *bool   `json:"allow_public"`
		PassiveMin       *int    `json:"ftp_passive_min"`
		PassiveMax       *int    `json:"ftp_passive_max"`
	}
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, (16<<10)+1))
	if err != nil || len(raw) > 16<<10 || json.Unmarshal(raw, &request) != nil {
		return errors.New("invalid public share request")
	}
	var result any
	err = editPublicShares(state, func(config *publicshare.Config) error {
		expires := func(current int64) (int64, error) {
			if request.ExpiresInHours == nil {
				return current, nil
			}
			hours := *request.ExpiresInHours
			if hours < 0 || hours > 24*365 {
				return 0, errors.New("expiry must be between 0 hours (never) and one year")
			}
			if hours == 0 {
				return 0, nil
			}
			return time.Now().Add(time.Duration(hours) * time.Hour).UnixMilli(), nil
		}
		password := func(current string) (string, error) {
			if request.GeneratePassword {
				return publicshare.GeneratePassword(10)
			}
			if request.Password != nil {
				return *request.Password, nil
			}
			return current, nil
		}
		switch args[1] {
		case "create":
			if request.Key != "" {
				// An app-maintained share is replaced in place, keeping its
				// links, so that a new path (an updated APK) stays reachable.
				for i := range config.Shares {
					share := &config.Shares[i]
					if share.Key != request.Key {
						continue
					}
					fresh, err := publicshare.NewShare(&publicshare.Config{}, request.Path, share.Name, "", true, true, 0)
					if err != nil {
						return err
					}
					share.Path, share.Kind, share.Alias, share.Disabled = fresh.Path, fresh.Kind, request.Alias, false
					if request.Name != nil && *request.Name != "" {
						share.Name = *request.Name
					}
					if request.ExpiresInHours != nil {
						if share.ExpiresAt, err = expires(0); err != nil {
							return err
						}
					}
					result = share.ID
					return nil
				}
			}
			pw, err := password("")
			if err != nil {
				return err
			}
			exp, err := expires(0)
			if err != nil {
				return err
			}
			name := ""
			if request.Name != nil {
				name = *request.Name
			}
			share, err := publicshare.NewShare(config, request.Path, name, pw,
				request.HTTP == nil || *request.HTTP, request.FTP == nil || *request.FTP, exp)
			if err != nil {
				return err
			}
			share.Alias, share.Key = request.Alias, request.Key
			config.Shares = append(config.Shares, share)
			result = share.ID
		case "update":
			for i := range config.Shares {
				share := &config.Shares[i]
				if share.ID != request.ID {
					continue
				}
				var err error
				if share.Password, err = password(share.Password); err != nil {
					return err
				}
				if share.ExpiresAt, err = expires(share.ExpiresAt); err != nil {
					return err
				}
				if request.Name != nil && *request.Name != "" {
					share.Name = *request.Name
				}
				if request.HTTP != nil {
					share.HTTP = *request.HTTP
				}
				if request.FTP != nil {
					share.FTP = *request.FTP
				}
				if !share.HTTP && !share.FTP {
					return errors.New("enable HTTP, FTP or both")
				}
				if request.Disabled != nil {
					share.Disabled = *request.Disabled
				}
				result = share.ID
				return nil
			}
			return errors.New("public share not found")
		case "remove":
			for i := range config.Shares {
				if config.Shares[i].ID == request.ID {
					config.Shares = append(config.Shares[:i], config.Shares[i+1:]...)
					result = true
					return nil
				}
			}
			return errors.New("public share not found")
		case "settings":
			for _, field := range []struct {
				value  *int
				target *int
			}{{request.HTTPPort, &config.HTTPPort}, {request.FTPPort, &config.FTPPort}, {request.PassiveMin, &config.PassiveMin}, {request.PassiveMax, &config.PassiveMax}} {
				if field.value != nil {
					*field.target = *field.value
				}
			}
			if request.AllowPublic != nil {
				config.AllowPublic = *request.AllowPublic
			}
			result = true
		default:
			return errors.New("unknown public share operation")
		}
		return nil
	})
	if err != nil {
		return err
	}
	config, _, err := publicshare.Load(state)
	if err != nil {
		return err
	}
	listing := publicShareListing(state, config)
	if id, ok := result.(string); ok {
		for _, view := range listing["shares"].([]publicShareView) {
			if view.ID == id {
				return output(view)
			}
		}
	}
	return output(listing)
}

func editPublicShares(state string, edit func(*publicshare.Config) error) error {
	lock, err := os.OpenFile(filepath.Join(state, publicshare.ConfigFile+".lock"), os.O_CREATE|os.O_RDWR|unix.O_CLOEXEC, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		return err
	}
	defer unix.Flock(int(lock.Fd()), unix.LOCK_UN)
	config, _, err := publicshare.Load(state)
	if err != nil {
		return err
	}
	if err := edit(config); err != nil {
		return err
	}
	return publicshare.Save(state, config)
}

func publicShareListing(state string, config *publicshare.Config) map[string]any {
	status := publicshare.ReadStatus(state)
	now := time.Now()
	running := status.Fresh(now)
	var addresses []string
	if running {
		addresses = status.Addresses
	} else {
		addresses = publicshare.LocalAddresses(nil)
	}
	usable := addresses[:0:0]
	for _, address := range addresses {
		// A link through a public address would be refused by the private-peer filter.
		if addr, err := netip.ParseAddr(address); err == nil && (config.AllowPublic || publicshare.PrivatePeer(addr)) {
			usable = append(usable, address)
		}
	}
	addresses = usable
	if len(addresses) == 0 {
		addresses = []string{"127.0.0.1"}
	}
	views := make([]publicShareView, 0, len(config.Shares))
	for _, share := range config.Shares {
		view := publicShareView{Share: share, Active: share.Active(now), HTTPURLs: []string{}, FTPURLs: []string{}}
		if _, err := os.Stat(share.Path); err != nil {
			view.Missing = true
		}
		for _, address := range addresses {
			if share.HTTP {
				host := net.JoinHostPort(address, strconv.Itoa(config.HTTPPort))
				if share.Code != "" {
					view.HTTPURLs = append(view.HTTPURLs, fmt.Sprintf("http://%s/%s", host, share.Code))
				} else {
					view.HTTPURLs = append(view.HTTPURLs, fmt.Sprintf("http://%s/s/%s/", host, share.Token))
				}
			}
			if share.FTP {
				view.FTPURLs = append(view.FTPURLs, fmt.Sprintf("ftp://%s@%s/", share.User, net.JoinHostPort(address, strconv.Itoa(config.FTPPort))))
			}
		}
		if running {
			if st, ok := status.Stats[share.ID]; ok {
				view.Downloads, view.LastAccess = st.Downloads, st.LastAccess
			}
		}
		views = append(views, view)
	}
	server := map[string]any{"running": running}
	if running {
		server["pid"] = status.PID
		server["http"] = status.HTTP
		server["ftp"] = status.FTP
		server["error"] = status.Error
	}
	return map[string]any{
		"http_port":       config.HTTPPort,
		"ftp_port":        config.FTPPort,
		"ftp_passive_min": config.PassiveMin,
		"ftp_passive_max": config.PassiveMax,
		"allow_public":    config.AllowPublic,
		"addresses":       addresses,
		"server":          server,
		"shares":          views,
	}
}
