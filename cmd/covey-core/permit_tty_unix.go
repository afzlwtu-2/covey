//go:build unix

// O_NOCTTY for the PermissionRequest hook's bell: writing to a pane's terminal must not make it the hook's controlling terminal.
package main

import "syscall"

const syscallNoCTTY = syscall.O_NOCTTY
