//go:build !slim || relay

// `covey-core push-gateway`: the loopback FCM sender that covey-relay calls to wake a dozing phone.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"covey/internal/push"
)

func pushGatewayMain(args []string) {
	if err := runPushGateway(args); err != nil {
		fmt.Fprintln(os.Stderr, "push-gateway:", err)
		os.Exit(1)
	}
}

func runPushGateway(args []string) error {
	fs := flag.NewFlagSet("push-gateway", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:4318", "loopback address covey-relay sends wakes to")
	key := fs.String("key", "", "Firebase service-account key file (mode 0600)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *key == "" {
		return errors.New("usage: covey-core push-gateway --key SERVICE_ACCOUNT.json [--listen 127.0.0.1:4318]")
	}
	sender, err := push.LoadServiceAccount(*key)
	if err != nil {
		return err
	}
	ln, err := push.Listen(*listen)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: push.Handler(sender), ReadHeaderTimeout: 5 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	fmt.Fprintf(os.Stderr, "push-gateway: project %s, listening on %s\n", sender.ProjectID, ln.Addr())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
