package connect_backup

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strconv"
	"time"
)

// The backup file format.
//
// Every backup so far was written by aws-sdk-go v1's private jsonutil package, and restores read it back with the
// same package. encodeBackup and decodeBackup replace it, keeping the format byte for byte, so the SDK can change
// (https://github.com/sethkor/connect-backup/issues/57) without changing what a backup holds or which backups restore:
//
//   - objects list their members by name, in byte order (the order v1's structs declared them in), with no spaces
//   - unset members are left out (see unset); set ones are written, zero or not
//   - timestamps are epoch seconds, a JSON number with up to three decimals (milliseconds)
//   - strings escape only '"', '\\' and control characters: "<", ">", "&" and non-ASCII are written as they are
//   - map keys are sorted; []byte is base64
//
// encoding/json can't be used: it writes timestamps as RFC 3339 strings and refuses epoch seconds when reading.

const (
	timestampFormatTag = "timestampFormat"
	iso8601Format      = "iso8601"
	iso8601OutputTime  = "2006-01-02T15:04:05.999999999Z"
)

var (
	timeType      = reflect.TypeOf(time.Time{})
	millisPerSec  = new(big.Float).SetInt64(1e3)
	errNotPointer = errors.New("decodeBackup needs a non-nil pointer")
)

// encodeBackup returns v as a backup file's content
func encodeBackup(v interface{}) ([]byte, error) {
	var buf bytes.Buffer
	err := encodeValue(&buf, reflect.ValueOf(v), "")
	return buf.Bytes(), err
}

// encodeValue writes v. A nil pointer writes nothing, as jsonutil did: a struct member that's nil is left out before
// this is reached, so that only matters for a nil inside a list or map, which the SDKs don't return.
func encodeValue(buf *bytes.Buffer, v reflect.Value, tag reflect.StructTag) error {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if !v.IsValid() {
		return nil
	}

	if v.Type() == timeType {
		return encodeTime(buf, v.Interface().(time.Time), tag)
	}

	switch v.Kind() {
	case reflect.Struct:
		return encodeStruct(buf, v)
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			if !v.IsNil() {
				buf.WriteByte('"')
				buf.WriteString(base64.StdEncoding.EncodeToString(v.Bytes()))
				buf.WriteByte('"')
			}
			return nil
		}
		buf.WriteByte('[')
		for i := 0; i < v.Len(); i++ {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := encodeValue(buf, v.Index(i), ""); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return fmt.Errorf("backup format: unsupported map key type %s", v.Type().Key())
		}
		keys := v.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeJSONString(buf, k.String())
			buf.WriteByte(':')
			if err := encodeValue(buf, v.MapIndex(k), ""); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case reflect.String:
		writeJSONString(buf, v.String())
	case reflect.Bool:
		buf.WriteString(strconv.FormatBool(v.Bool()))
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		buf.WriteString(strconv.FormatInt(v.Int(), 10))
	case reflect.Float32, reflect.Float64:
		f := v.Float()
		switch {
		case math.IsNaN(f):
			writeJSONString(buf, "NaN")
		case math.IsInf(f, 1):
			writeJSONString(buf, "Infinity")
		case math.IsInf(f, -1):
			writeJSONString(buf, "-Infinity")
		default:
			buf.WriteString(strconv.FormatFloat(f, 'f', -1, 64))
		}
	default:
		return fmt.Errorf("backup format: unsupported type %s", v.Type())
	}
	return nil
}

// jsonField is a struct member as the backup format names it
type jsonField struct {
	name  string
	index int
}

// jsonFields lists the members of struct type t that go in a backup, sorted by name. Unexported members are left out,
// and so are those aws-sdk-go v1 kept out of a request body.
func jsonFields(t reflect.Type) []jsonField {
	var fields []jsonField
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" || f.Tag.Get("json") == "-" || f.Tag.Get("location") != "" || f.Tag.Get("ignore") != "" {
			continue
		}
		name := f.Name
		if loc := f.Tag.Get("locationName"); loc != "" {
			name = loc
		}
		fields = append(fields, jsonField{name: name, index: i})
	}
	sort.SliceStable(fields, func(i, j int) bool { return fields[i].name < fields[j].name })
	return fields
}

// unset reports whether a struct member is left out of a backup: a nil pointer, slice, map or interface, an empty
// string-valued member (an enum that wasn't set) or a false bool.
//
// aws-sdk-go v1 held every member by pointer, so it left out exactly what the API didn't send. v2 holds members with a
// default by value, and can't tell one the API didn't send from its zero. A false bool (RoutingProfile.IsDefault,
// UserPhoneConfig.AutoAccept) is left out and a zero number (RoutingProfileQueueConfigSummary.Delay, which the API
// always sends) is written, which keeps testdata/golden as v1 wrote it; either way it restores as the same value.
func unset(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Interface:
		return v.IsNil()
	case reflect.String:
		return v.Len() == 0
	case reflect.Bool:
		return !v.Bool()
	}
	return false
}

func encodeStruct(buf *bytes.Buffer, v reflect.Value) error {
	buf.WriteByte('{')
	first := true
	for _, f := range jsonFields(v.Type()) {
		member := v.Field(f.index)
		if unset(member) {
			continue
		}
		if !first {
			buf.WriteByte(',')
		}
		first = false
		writeJSONString(buf, f.name)
		buf.WriteByte(':')
		if err := encodeValue(buf, member, v.Type().Field(f.index).Tag); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

// encodeTime writes epoch seconds to the millisecond, or an ISO 8601 string for a member tagged so
func encodeTime(buf *bytes.Buffer, t time.Time, tag reflect.StructTag) error {
	t = t.UTC().Truncate(time.Millisecond)
	switch format := tag.Get(timestampFormatTag); format {
	case "", "unixTimestamp":
		ms := t.UnixNano() / int64(time.Millisecond)
		buf.WriteString(strconv.FormatFloat(float64(ms)/1e3, 'f', -1, 64))
	case iso8601Format:
		buf.WriteString(`"` + t.Format(iso8601OutputTime) + `"`)
	default:
		return fmt.Errorf("backup format: unsupported timestamp format %q", format)
	}
	return nil
}

const hexDigits = "0123456789abcdef"

// writeJSONString writes s quoted, escaping only what JSON requires
func writeJSONString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		case '\n':
			buf.WriteString(`\n`)
		default:
			if c < 0x20 {
				buf.WriteString(`\u00`)
				buf.WriteByte(hexDigits[c>>4])
				buf.WriteByte(hexDigits[c&0xF])
			} else {
				buf.WriteByte(c)
			}
		}
	}
	buf.WriteByte('"')
}

// decodeBackup reads a backup file's content into v, a pointer to the struct, list or map it was written from. Members
// the file doesn't have stay as they are, and members v doesn't have are ignored, so a backup written by an older or
// newer version restores. Empty content is an error.
func decodeBackup(data []byte, v interface{}) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errNotPointer
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out interface{}
	if err := dec.Decode(&out); err != nil {
		if err == io.EOF {
			return errors.New("backup format: the file is empty")
		}
		return err
	}
	return decodeValue(rv.Elem(), out, "")
}

// decodeValue sets v, which is settable, from data, a value encoding/json decoded with UseNumber. A JSON null leaves
// v as it is.
func decodeValue(v reflect.Value, data interface{}, tag reflect.StructTag) error {
	if data == nil {
		return nil
	}
	if v.Kind() == reflect.Pointer {
		elem := reflect.New(v.Type().Elem())
		if !v.IsNil() {
			elem = v
		}
		if err := decodeValue(elem.Elem(), data, tag); err != nil {
			return err
		}
		v.Set(elem)
		return nil
	}

	if v.Type() == timeType {
		t, err := decodeTime(data, tag)
		if err != nil {
			return err
		}
		v.Set(reflect.ValueOf(t))
		return nil
	}

	switch v.Kind() {
	case reflect.Struct:
		obj, ok := data.(map[string]interface{})
		if !ok {
			return fmt.Errorf("backup format: %s: want an object, got %T", v.Type(), data)
		}
		for _, f := range jsonFields(v.Type()) {
			if err := decodeValue(v.Field(f.index), obj[f.name], v.Type().Field(f.index).Tag); err != nil {
				return fmt.Errorf("%s: %w", f.name, err)
			}
		}
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			s, ok := data.(string)
			if !ok {
				return fmt.Errorf("backup format: %s: want a base64 string, got %T", v.Type(), data)
			}
			b, err := base64.StdEncoding.DecodeString(s)
			if err != nil {
				return err
			}
			v.SetBytes(b)
			return nil
		}
		list, ok := data.([]interface{})
		if !ok {
			return fmt.Errorf("backup format: %s: want a list, got %T", v.Type(), data)
		}
		s := reflect.MakeSlice(v.Type(), len(list), len(list))
		for i, item := range list {
			if err := decodeValue(s.Index(i), item, ""); err != nil {
				return err
			}
		}
		v.Set(s)
	case reflect.Map:
		obj, ok := data.(map[string]interface{})
		if !ok || v.Type().Key().Kind() != reflect.String {
			return fmt.Errorf("backup format: %s: want an object, got %T", v.Type(), data)
		}
		if v.IsNil() {
			v.Set(reflect.MakeMap(v.Type()))
		}
		for k, item := range obj {
			elem := reflect.New(v.Type().Elem()).Elem()
			if err := decodeValue(elem, item, ""); err != nil {
				return err
			}
			v.SetMapIndex(reflect.ValueOf(k).Convert(v.Type().Key()), elem)
		}
	case reflect.String:
		s, ok := data.(string)
		if !ok {
			return fmt.Errorf("backup format: %s: want a string, got %T", v.Type(), data)
		}
		v.SetString(s)
	case reflect.Bool:
		b, ok := data.(bool)
		if !ok {
			return fmt.Errorf("backup format: %s: want true or false, got %T", v.Type(), data)
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, ok := data.(json.Number)
		if !ok {
			return fmt.Errorf("backup format: %s: want a number, got %T", v.Type(), data)
		}
		i, err := n.Int64()
		if err != nil {
			return fmt.Errorf("backup format: %s: %w", v.Type(), err)
		}
		if v.OverflowInt(i) {
			return fmt.Errorf("backup format: %s: %d is out of range", v.Type(), i)
		}
		v.SetInt(i)
	case reflect.Float32, reflect.Float64:
		f, err := decodeFloat(data)
		if err != nil {
			return fmt.Errorf("backup format: %s: %w", v.Type(), err)
		}
		v.SetFloat(f)
	default:
		return fmt.Errorf("backup format: unsupported type %s", v.Type())
	}
	return nil
}

func decodeFloat(data interface{}) (float64, error) {
	switch d := data.(type) {
	case json.Number:
		return d.Float64()
	case string:
		switch d {
		case "NaN":
			return math.NaN(), nil
		case "Infinity":
			return math.Inf(1), nil
		case "-Infinity":
			return math.Inf(-1), nil
		}
	}
	return 0, fmt.Errorf("want a number, got %v", data)
}

// decodeTime reads epoch seconds (to the millisecond, as written) or an ISO 8601 string
func decodeTime(data interface{}, tag reflect.StructTag) (time.Time, error) {
	switch d := data.(type) {
	case json.Number:
		f, ok := new(big.Float).SetString(d.String())
		if !ok {
			return time.Time{}, fmt.Errorf("backup format: %q is not a timestamp", d.String())
		}
		ms, _ := f.Mul(f, millisPerSec).Int64()
		return time.Unix(0, ms*int64(time.Millisecond)).UTC(), nil
	case string:
		if format := tag.Get(timestampFormatTag); format != "" && format != iso8601Format && format != "unixTimestamp" {
			return time.Time{}, fmt.Errorf("backup format: unsupported timestamp format %q", format)
		}
		return time.Parse(time.RFC3339Nano, d)
	}
	return time.Time{}, fmt.Errorf("backup format: want a timestamp, got %T", data)
}
