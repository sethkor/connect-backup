package connect_backup

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode/utf8"
)

// maxFileName is the longest file name, in bytes, that Linux, macOS and Windows all take for one path element
const maxFileName = 255

// longNameMark joins a long name's cut-down escaped form to the hash of the whole name. It is an escaped "~", which
// escapeName never writes (it only escapes bytes it has to), so a cut-down name can't equal another name's escaped form.
const longNameMark = "%7E"

// safeFileName turns a Connect object's name into its backup file's name: the name plus ".json", as one path element
// that's safe in a folder on Linux, macOS and Windows and as one part of an S3 key. Anyone who can name a Connect
// object picks the name, so it must not be able to choose where the backup writes
// (https://github.com/sethkor/connect-backup/issues/85).
//
// Bytes that would split or escape the path, or that Windows refuses in a file name, are percent-encoded as %XX:
// "/" and "\", the Windows set <>:"|?*, control characters (0x00-0x1F, 0x7F) and bytes that aren't valid UTF-8. The
// first letter of a name Windows reserves (CON, PRN, AUX, NUL, COM0-9, LPT0-9 and the like, whatever the extension)
// is encoded too. A "%" is encoded only when two hex digits follow it, so "100% sure" stays as it is.
//
// The mapping is deterministic, and a name that needs none of this comes out unchanged, so backups made before it
// keep their file names and S3 keys. Two different names can't share a file: decoding each %XX back to its byte
// returns the original name, since a "%" that wasn't encoded is never followed by two hex digits in the output (the
// byte after it is either a non-hex byte from the name or the "%" of an escape). The ".json" ending means the element
// is never "." or "..", and never ends in a dot or a space, which Windows would drop.
//
// An escaped name too long for one path element is cut, at a character or escape boundary, and ends with
// longNameMark and the first 128 bits of the SHA-256 of the whole name, which keeps long names apart from each other.
//
// Case isn't changed, so names differing only in case share a file on a case-insensitive file system (macOS and Windows
// by default): a backup to one refuses the second (FileWriter.claim).
func safeFileName(name string) string {
	return safeName(name, jsonExtn)
}

// safeName is safeFileName with extn, a "." and a few letters or digits no longer than ".json", in place of ".json":
// a prompt's audio file is named for the prompt and keeps its own extension (".wav"), so it sits next to the prompt's
// JSON. Whether a name is cut, and where, is worked out for ".json" whatever extn is, so the audio's name is always
// the JSON's with the extension swapped.
func safeName(name, extn string) string {
	parts := escapeName(name)
	if len(parts) > 0 && reservedOnWindows(strings.Join(parts, "")) {
		parts[0] = escapeBytes(parts[0])
	}
	escaped := strings.Join(parts, "")
	if len(escaped)+len(jsonExtn) <= maxFileName {
		return escaped + extn
	}

	sum := sha256.Sum256([]byte(name))
	mark := longNameMark + hex.EncodeToString(sum[:16])
	var b strings.Builder
	for _, p := range parts {
		if b.Len()+len(p)+len(mark)+len(jsonExtn) > maxFileName {
			break
		}
		b.WriteString(p)
	}
	return b.String() + mark + extn
}

// escapeName splits name into its characters, each either as it is or percent-encoded, so a long name can be cut
// without splitting a character or an escape
func escapeName(name string) []string {
	var parts []string
	for i := 0; i < len(name); {
		r, size := utf8.DecodeRuneInString(name[i:])
		c := name[i : i+size]
		switch {
		case r == utf8.RuneError && size == 1, // not valid UTF-8, which S3 keys must be
			r < 0x20, r == 0x7f, // control characters
			strings.ContainsRune(`/\<>:"|?*`, r),
			r == '%' && i+2 < len(name) && isHex(name[i+1]) && isHex(name[i+2]):
			c = escapeBytes(c)
		}
		parts = append(parts, c)
		i += size
	}
	return parts
}

func escapeBytes(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		fmt.Fprintf(&b, "%%%02X", s[i])
	}
	return b.String()
}

func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// reservedOnWindows reports whether Windows treats a file whose name starts with escaped as a device, whatever its
// extension: the part before the first dot, less trailing spaces, is a reserved device name in any case
func reservedOnWindows(escaped string) bool {
	base, _, _ := strings.Cut(escaped, ".")
	switch strings.ToUpper(strings.TrimRight(base, " ")) {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$",
		"COM0", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9", "COM¹", "COM²", "COM³",
		"LPT0", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9", "LPT¹", "LPT²", "LPT³":
		return true
	}
	return false
}
