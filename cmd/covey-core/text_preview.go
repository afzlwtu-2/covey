//go:build !slim || files || vaults

// The text preview size shared by local, vault and paired-device Files, and the cut that keeps it valid UTF-8.
package main

import "unicode/utf8"

// textPreviewLimit is how much of a file the text preview shows. Media files
// stream instead, so this only bounds plain text and unknown types.
const textPreviewLimit = 1 << 20

// trimPartialRune drops a multi-byte character the preview cut split in two.
func trimPartialRune(data []byte, cut bool) []byte {
	for i := 0; cut && i < 3 && len(data) > 0 && !utf8.Valid(data); i++ {
		data = data[:len(data)-1]
	}
	return data
}
