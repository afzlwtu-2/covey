//go:build !unix

// Where there is no O_NOCTTY, the PermissionRequest hook's bell opens the terminal plainly.
package main

const syscallNoCTTY = 0
