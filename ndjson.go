package connect_backup

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
)

// NDJSONWriter writes a backup as newline-delimited JSON: one object on each line, for each file a FileWriter would
// write but prompt audio, saying what it is, so the whole backup is one stream a script can read
// (https://github.com/sethkor/connect-backup/issues/64). Its members, in this order:
//
//	instance  the instance's ID, since one backup can hold several
//	type      the kind of item, a ConnectElement: its folder, or in common/ its file's name without .json
//	file      the item's file in a file backup, under the instance's folder: "/" on every system
//	item      the JSON that file holds, less any spaces between its tokens
//
// It's safe for concurrent use: each line is one Write, made alone.
type NDJSONWriter struct {
	// Out takes the lines. Nil is os.Stdout.
	Out io.Writer

	mu       sync.Mutex
	instance string
	// failed is the first write's error. A line may have been cut short there, which another would run into, so
	// nothing more is written, and every later item fails with it.
	failed error
}

func (w *NDJSONWriter) init(instance string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.instance = instance
	return nil
}

func (w *NDJSONWriter) write(result interface{}) error {
	file, err := buildPrefix("/", result)
	if err != nil {
		return err
	}
	return w.writeItemLine(file, result)
}

func (w *NDJSONWriter) writeList(name string, result interface{}) error {
	file, err := buildPrefixList(name, "/", result)
	if err != nil {
		return err
	}
	return w.writeItemLine(file, result)
}

func (w *NDJSONWriter) writeFlowString(name string, flow string) error {
	return w.writeLine(string(FlowsRaw)+"/"+safeFileName(name), []byte(flow))
}

func (w *NDJSONWriter) writeItemLine(file string, result interface{}) error {
	item, err := encodeBackup(result)
	if err != nil {
		return err
	}
	return w.writeLine(file, item)
}

// lineSeparators escapes the characters JSON allows as they are inside a string but some readers end a line at
// (Python's str.splitlines, for one): NEL, LINE SEPARATOR and PARAGRAPH SEPARATOR. In valid JSON they're only ever in a
// string, so this changes no value.
var lineSeparators = strings.NewReplacer("\u0085", `\u0085`, "\u2028", `\u2028`, "\u2029", `\u2029`)

// writeLine writes one line: item, JSON that may span lines (a raw flow's content), and what it is. An item that isn't
// valid JSON is an error, and isn't written.
func (w *NDJSONWriter) writeLine(file string, item []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()

	kind, name, _ := strings.Cut(file, "/")
	if kind == common {
		kind = strings.TrimSuffix(name, jsonExtn)
	}
	var line bytes.Buffer
	line.WriteString(`{"instance":`)
	writeJSONString(&line, w.instance)
	line.WriteString(`,"type":`)
	writeJSONString(&line, kind)
	line.WriteString(`,"file":`)
	writeJSONString(&line, file)
	line.WriteString(`,"item":`)
	if err := json.Compact(&line, item); err != nil {
		return err
	}
	line.WriteString("}\n")

	if w.failed != nil {
		return fmt.Errorf("not written, since an earlier write failed: %w", w.failed)
	}
	out := w.Out
	if out == nil {
		out = os.Stdout
	}
	_, w.failed = io.WriteString(out, lineSeparators.Replace(line.String()))
	return w.failed
}
