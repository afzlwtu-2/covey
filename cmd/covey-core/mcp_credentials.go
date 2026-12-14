// Uses named Agent Hub credentials from MCP without returning their values.
package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"covey/internal/agentchat"
	"covey/internal/hubstore"
)

var credentialEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func toolCredentialNames(ctx context.Context, e *mcpEnv, _ map[string]any) (any, error) {
	var out struct {
		Entries []hubstore.Entry `json:"entries"`
	}
	err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/hub/secrets", nil, &out)
	return out, err
}

func toolCredentialRun(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	name, variable, argv := argString(a, "name"), argString(a, "variable"), argStrings(a, "argv")
	if !hubstore.ValidName(name) || len(argv) == 0 || variable != "" && !credentialEnvName.MatchString(variable) {
		return nil, errors.New("credential name, argv and a valid environment variable are required")
	}
	wait := min(max(argInt(a, "wait", 45), 0), 55)
	q := url.Values{"name": {name}, "chat": {e.secretChat(ctx)}, "wait": {strconv.Itoa(wait)}}
	var secret agentchat.SecretValue
	if err := e.chatAPI(ctx, http.MethodGet, agentchat.Prefix+"/hub/secrets/item?"+q.Encode(), nil, &secret); err != nil {
		if e.chat == "" && errors.Is(err, hubstore.ErrLocked) || e.chat == "" && strings.Contains(err.Error(), "locked") {
			return nil, errors.New("credentials are locked for this terminal: start the agent with `covey agents` and unlock them there, or unlock the Agent Hub in Covey")
		}
		return nil, err
	}
	var env []string
	if variable == "" && secret.Entry.Kind == hubstore.KindEnv {
		env = parseEnvFile(secret.Value)
	} else if variable != "" && !strings.ContainsRune(string(secret.Value), 0) {
		env = []string{variable + "=" + string(secret.Value)}
	}
	if len(env) == 0 {
		return nil, errors.New("choose an environment variable for a text credential or use an Env file entry")
	}
	child, cancel := context.WithTimeout(ctx, time.Duration(min(max(argInt(a, "timeout", 120), 1), 600))*time.Second)
	defer cancel()
	cmd := exec.CommandContext(child, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Run(); err != nil {
		if child.Err() != nil {
			return nil, child.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return map[string]int{"exit_code": exit.ExitCode()}, nil
		}
		return nil, err
	}
	return map[string]int{"exit_code": 0}, nil
}

func toolCredentialStoreFile(ctx context.Context, e *mcpEnv, a map[string]any) (any, error) {
	name, filename := argString(a, "name"), argString(a, "file")
	if !hubstore.ValidName(name) || !filepath.IsAbs(filename) {
		return nil, errors.New("a credential name and absolute file path are required")
	}
	info, err := os.Stat(filename)
	if err != nil || !info.Mode().IsRegular() || info.Size() > hubstore.MaxValue {
		return nil, errors.New("the source must be a regular credential file within the size limit")
	}
	file, err := os.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, hubstore.MaxValue+1))
	if err != nil {
		return nil, err
	}
	if len(data) > hubstore.MaxValue {
		return nil, hubstore.ErrTooBig
	}
	entry := hubstore.Guess(name)
	if kind := argString(a, "kind"); kind != "" {
		entry.Kind = kind
	}
	entry.Rotating = entry.Rotating || argBool(a, "rotating")
	var out hubstore.Entry
	err = e.chatAPI(ctx, http.MethodPost, agentchat.Prefix+"/hub/secrets/item",
		agentchat.SecretWrite{Entry: entry, Value: data, Chat: e.secretChat(ctx)}, &out)
	return out, err
}
