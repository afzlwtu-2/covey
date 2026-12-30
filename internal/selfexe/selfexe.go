// Package selfexe finds the Covey program that commands and saved settings must start: Covey itself, also from inside an add-on's separate program.
package selfexe

import (
	"os"
	"strings"
)

// Program is the add-on this program belongs to, set when it is linked; empty in Covey itself.
var Program string

const env = "COVEY_CORE"

// Path is Covey's own executable. An add-on's program gets it from the Covey that started it.
func Path() (string, error) {
	if core := os.Getenv(env); Program != "" && core != "" {
		return core, nil
	}
	return os.Executable()
}

// Environ is environ with this Covey as the one an add-on's program calls back.
func Environ(environ []string) []string {
	core, err := Path()
	if err != nil {
		return environ
	}
	out := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if !strings.HasPrefix(kv, env+"=") {
			out = append(out, kv)
		}
	}
	return append(out, env+"="+core)
}
